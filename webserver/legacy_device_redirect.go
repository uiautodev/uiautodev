package webserver

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/labstack/echo/v4"
)

// parseLegacyDevicePagePath matches the legacy page addresses that still
// redirect to session URLs. Session addresses (s-...) and API routes are not
// matched.
func parseLegacyDevicePagePath(path string) (deviceID string, embed bool, ok bool) {
	const prefix = "/device/"
	if !strings.HasPrefix(path, prefix) {
		return "", false, false
	}
	rest := strings.TrimPrefix(path, prefix)
	if rest == "" || strings.Contains(rest, "/") {
		if strings.HasSuffix(rest, "/embed") {
			raw := strings.TrimSuffix(rest, "/embed")
			if raw == "" || strings.Contains(raw, "/") {
				return "", false, false
			}
			decoded, err := url.PathUnescape(raw)
			if err != nil {
				return "", false, false
			}
			if strings.HasPrefix(decoded, sessionIDPrefix) {
				return "", false, false
			}
			return decoded, true, true
		}
		return "", false, false
	}
	decoded, err := url.PathUnescape(rest)
	if err != nil || decoded == "" || strings.HasPrefix(decoded, sessionIDPrefix) {
		return "", false, false
	}
	return decoded, false, true
}

// legacyDeviceRedirectMiddleware turns a direct request for the old
// /device/<device_id> (and /embed) page address into a 307 redirect to the
// caller's session URL. Feasibility failures (busy, observers disabled,
// missing nickname, unknown device) pass through to the SPA so the existing
// page state can render the reason.
func legacyDeviceRedirectMiddleware() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			method := c.Request().Method
			if method != http.MethodGet && method != http.MethodHead {
				return next(c)
			}
			deviceID, embed, ok := parseLegacyDevicePagePath(c.Request().URL.Path)
			if !ok {
				return next(c)
			}
			identity, ok := identityFrom(c)
			cfg := getAccessConfig()
			if !ok || (cfg.Auth.RequireIdentity && identity.Anonymous) {
				return next(c)
			}
			filter := deviceAccessFrom(c)
			if filter != nil && !filter.Allowed(deviceID) {
				return next(c)
			}
			mode := AccessModeControl
			if strings.EqualFold(c.QueryParam("mode"), string(AccessModeReadOnly)) {
				mode = AccessModeReadOnly
			}
			if cfg.Presence.Enabled {
				if mode == AccessModeControl && !canOccupyDevice(&identity.Identity) {
					return next(c)
				}
				if clusterDeviceUnavailable(deviceID) {
					if presenceManagerInstance.HasDeviceSessions(deviceID) {
						presenceManagerInstance.ReleaseOfflineDevice(deviceID)
					}
					return next(c)
				}
				if !presenceManagerInstance.HasSessions(deviceID, identity.ID) {
					if perr := checkPresenceDevice(newDeviceInventory(), deviceID); perr != nil {
						return next(c)
					}
				}
			}
			occ, perr := presenceManagerInstance.acquire(deviceID, *identity, mode, false, clientIP(c), c.Request().UserAgent(), 0)
			if perr != nil || occ.SessionID == "" {
				return next(c)
			}
			dest := "/device/" + occ.SessionID
			if embed {
				dest += "/embed"
			}
			if raw := c.Request().URL.RawQuery; raw != "" {
				dest += "?" + raw
			}
			c.Response().Header().Set("Cache-Control", "no-store")
			c.Response().Header().Set("Vary", "Cookie, Authorization, X-Forwarded-User, X-Auth-Request-User, X-Forwarded-Preferred-Username, X-Forwarded-Email, X-Auth-Request-Email")
			return c.Redirect(http.StatusTemporaryRedirect, dest)
		}
	}
}
