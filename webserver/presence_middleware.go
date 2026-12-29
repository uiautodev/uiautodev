package webserver

import (
	"context"
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"

	"github.com/uiautodev/uiautodev/webserver/cluster"
)

// isDeviceFileWrite reports whether the method/path is a device file write
// (PUT/DELETE under /files or PUT /directories). GET file listing/download is
// read-only.
func isDeviceFileWrite(method, path string) bool {
	if method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions {
		return false
	}
	const prefix = "/api/v1/devices/"
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	_, subpath, ok := strings.Cut(strings.TrimPrefix(path, prefix), "/")
	if !ok {
		return false
	}
	return subpath == "files" || strings.HasPrefix(subpath, "files/") ||
		subpath == "directories" || strings.HasPrefix(subpath, "directories/")
}

// isControlRequest reports whether the request mutates or controls a device.
func isControlRequest(c echo.Context) bool {
	method := c.Request().Method
	path := c.Request().URL.Path
	if method == http.MethodGet || method == http.MethodHead {
		return strings.HasSuffix(path, "/connect")
	}
	if method == http.MethodOptions {
		return false
	}
	switch {
	case strings.HasPrefix(path, "/proxy/devices/"):
		return true
	case strings.Contains(path, "/actions/"):
		return true
	case strings.HasSuffix(path, "/shell"):
		return true
	case strings.HasSuffix(path, "/connect"):
		return true
	case strings.HasSuffix(path, "/clipboard"), strings.HasSuffix(path, "/location"), strings.HasSuffix(path, "/settings"):
		return true
	case strings.HasSuffix(path, "/start"), strings.HasSuffix(path, "/stop"):
		return true
	case method == http.MethodDelete && strings.Contains(path, "/apps/"):
		// Uninstalling an app mutates the device.
		return true
	case method == http.MethodPost && strings.HasSuffix(path, "/apps"):
		// Installing a package changes the device, while GET .../apps only
		// lists packages and stays readable for observers.
		return true
	case isDeviceFileWrite(method, path):
		// File and directory writes mutate the device; GET file listing and
		// download remain readable.
		return true
	}
	return false
}

// isPresenceEndpoint reports whether the path is served by the presence API
// itself and must bypass the presence middleware.
func isPresenceEndpoint(c echo.Context) bool {
	return strings.HasSuffix(c.Request().URL.Path, "/presence")
}

// isClusterPeerRequest reports whether an upstream master forwarded the
// request and already enforced device presence for its own users. The slave
// must not apply a second check: it sees only the master's transport (no caller
// cookie) and would treat every master user as a different, read-only identity.
//
// Push traffic is authenticated by the tunnel marker. Direct traffic must use
// a named API token created on the slave plus the occupancy mode header the
// master adds. Persisted user tokens belong to login users (who can read them
// from /api/v1/me), so anonymous, login, user-token and observer-token requests
// carrying the same header are not trusted.
func isClusterPeerRequest(c echo.Context) bool {
	if cluster.IsTunnelRequest(c.Request().Context()) {
		return true
	}
	identity, ok := identityFrom(c)
	if !ok || identity.Source != AuthSourceToken || identity.UserToken != "" || !tokenRoleAllowsControl(identity.TokenRole) {
		return false
	}
	return cluster.ValidPresenceMode(c.Request().Header.Get(cluster.PresenceModeHeader))
}

// isDeviceInfoRequest reports a plain GET of one device's metadata, used by
// the device list to fetch model/product in the background. Match the route
// pattern rather than the decoded path so percent-encoded IDs stay passive.
func isDeviceInfoRequest(c echo.Context) bool {
	return c.Request().Method == http.MethodGet && c.Path() == "/api/v1/devices/:device_id"
}

func isMetaRequest(c echo.Context) bool {
	return strings.HasSuffix(c.Request().URL.Path, "/meta")
}

// isPassiveRequest reports device requests that must not claim a device by
// themselves, such as editing metadata or reading device info from the device
// list. They still refresh an existing session.
func isPassiveRequest(c echo.Context) bool {
	return isMetaRequest(c) || isDeviceInfoRequest(c)
}

func writePresenceError(c echo.Context, err *PresenceError) error {
	return c.JSONPretty(err.Status, APIResponse{
		Code:    err.Status,
		Message: err.Code,
		Data:    err.Occupancy,
	}, "  ")
}

// presenceMiddleware auto-creates sessions for device requests, refreshes their
// last-seen time and enforces the read-only/observer rules.
func sessionExemptRequest(c echo.Context) bool {
	path := c.Request().URL.Path
	method := c.Request().Method
	if method == http.MethodGet && c.Path() == "/api/v1/devices/:device_id" {
		return true
	}
	if strings.HasSuffix(path, "/meta") {
		return true
	}
	if method == http.MethodDelete && c.Path() == "/api/v1/devices/:device_id/connect" {
		return true
	}
	return false
}

func sessionMiddleware() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			deviceID := c.Param("device_id")
			if deviceID == "" || isPresenceEndpoint(c) {
				return next(c)
			}
			if c.Request().Method == http.MethodOptions {
				return next(c)
			}
			if isClusterPeerRequest(c) {
				if cluster.ProxiedReadOnly(c.Request()) {
					if isControlRequest(c) {
						return writePresenceError(c, &PresenceError{
							Status:    http.StatusForbidden,
							Code:      "readonly",
							Message:   "read-only session cannot control the device",
							Occupancy: freeOccupancy(deviceID),
						})
					}
					ctx := cluster.WithPresenceReadOnly(c.Request().Context(), true)
					c.SetRequest(c.Request().WithContext(ctx))
				}
				return next(c)
			}
			identity, ok := identityFrom(c)
			if ok {
				ctx := context.WithValue(c.Request().Context(), streamOwnerContextKey{}, streamOwner{
					IdentityID: identity.ID,
					Source:     identity.Source,
				})
				c.SetRequest(c.Request().WithContext(ctx))
			}
			pathSessionID := sessionPathSessionID(c)
			if sessionExemptRequest(c) && pathSessionID == "" {
				if ok && isDeviceInfoRequest(c) && getAccessConfig().Presence.Enabled {
					if perr := checkPresenceDevice(newDeviceInventory(), deviceID); perr != nil {
						return writePresenceError(c, perr)
					}
				}
				return next(c)
			}
			if !ok {
				return writePresenceError(c, &PresenceError{Status: http.StatusUnauthorized, Code: "identity_required", Message: "identity required", Occupancy: freeOccupancy(deviceID)})
			}
			sessionID := pathSessionID
			if sessionID == "" {
				return writePresenceError(c, &PresenceError{
					Status:    http.StatusBadRequest,
					Code:      "session_required",
					Message:   "use the device session path /api/v1/devices/s-<session_id>/...",
					Occupancy: freeOccupancy(deviceID),
				})
			}
			if pathSessionID != "" {
				deviceID = sessionPathDeviceID(c, "")
			}
			mode, perr := presenceManagerInstance.ResolveSession(sessionID, deviceID)
			if perr != nil {
				return writePresenceError(c, perr)
			}
			if (mode == AccessModeReadOnly || isObserverIdentity(&identity.Identity)) && isControlRequest(c) {
				occ := presenceManagerInstance.Occupancy(deviceID, &identity.Identity, sessionID)
				return writePresenceError(c, &PresenceError{
					Status:    http.StatusForbidden,
					Code:      "readonly",
					Message:   "read-only session cannot control the device",
					Occupancy: occ,
				})
			}
			ref := &presenceSessionRef{DeviceID: deviceID, SessionID: sessionID}
			c.Set(presenceCtxKey, ref)
			ctx := context.WithValue(c.Request().Context(), presenceContextKey{}, ref)
			ctx = cluster.WithPresenceReadOnly(ctx, mode == AccessModeReadOnly)
			c.SetRequest(c.Request().WithContext(ctx))
			return next(c)
		}
	}
}
