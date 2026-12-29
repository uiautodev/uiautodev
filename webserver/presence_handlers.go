package webserver

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/labstack/echo/v4"
)

// presencePutRequest is the body of the single-device presence endpoint.
type presencePutRequest struct {
	Mode     DeviceAccessMode `json:"mode,omitempty"`
	Takeover bool             `json:"takeover,omitempty"`
	// TTL is an optional Go duration string ("2h", "30m") requesting an
	// explicit lease on the device. Empty keeps the session's current lease;
	// a fresh API token/MCP control session without a lease gets the default
	// 12h lease, while browser/anonymous/read-only callers stay on idle_timeout.
	TTL string `json:"ttl,omitempty" example:"30m"`
}

// presenceBatchRequest is the body of the batch presence endpoint.
type presenceBatchRequest struct {
	Devices map[string]presencePutRequest `json:"devices" example:"{\"emulator-5554\":{\"ttl\":\"30m\"}}"`
}

// presenceEnabled reports whether this process tracks device occupancy. The
// desktop app is a trusted single-user client and always runs without it.
func presenceEnabled() bool {
	return getAccessConfig().Presence.Enabled
}

// Acquires or renews the caller's presence session on a device. A device that
// does not currently exist is rejected with 404 and an inventory failure with
// 503; renewing an existing session still succeeds so a heartbeat survives a
// temporary inventory failure.
//
// Request: JSON {mode?: `control`|`observe`, takeover?: boolean, ttl?: duration string (default 12h for API token/MCP control)}
// Response: APIResponse{data: Occupancy}
func presencePutHandler(c echo.Context) error {
	deviceID := c.Param("device_id")
	identity, ok := identityFrom(c)
	if !ok {
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{Code: 500, Message: "identity unavailable"}, "  ")
	}
	var req presencePutRequest
	if err := c.Bind(&req); err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid request body: " + err.Error()}, "  ")
	}
	if req.Mode != "" && !req.Mode.Valid() {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid mode"}, "  ")
	}
	ttl, err := parseLeaseTTL(req.TTL)
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid ttl: " + err.Error()}, "  ")
	}
	sessionID := sessionPathSessionID(c)
	mode := req.Mode
	if sessionID != "" {
		existingMode, owner, perr := presenceManagerInstance.ResolveSessionAccess(sessionID, deviceID, identity.ID)
		if perr != nil {
			return writePresenceError(c, perr)
		}
		if !owner {
			// The link is shared: viewers renew it by using it, but only the
			// applicant may change its mode, takeover or lease.
			occ, ok := presenceManagerInstance.SessionOccupancy(sessionID, identity.ID)
			if !ok {
				return writePresenceError(c, &PresenceError{Status: http.StatusGone, Code: "session_ended", Message: "session not found", Occupancy: freeOccupancy(deviceID)})
			}
			if req.Mode != "" || req.Takeover || req.TTL != "" {
				return writePresenceError(c, &PresenceError{
					Status:    http.StatusForbidden,
					Code:      "session_not_owner",
					Message:   "only the session owner can change it",
					Occupancy: occ,
				})
			}
			return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok", Data: occ}, "  ")
		}
		if mode == "" {
			mode = existingMode
		}
	}
	if mode == "" {
		mode = AccessModeControl
	}
	if getAccessConfig().Presence.Enabled {
		if mode == AccessModeControl && !canOccupyDevice(&identity.Identity) {
			return c.JSONPretty(http.StatusForbidden, APIResponse{Code: http.StatusForbidden, Message: "nickname required to occupy devices"}, "  ")
		}
		if clusterDeviceUnavailable(deviceID) {
			if presenceManagerInstance.HasDeviceSessions(deviceID) {
				presenceManagerInstance.ReleaseOfflineDevice(deviceID)
			}
			return c.JSONPretty(http.StatusNotFound, APIResponse{Code: 404, Message: "device_not_found"}, "  ")
		}
		if !presenceManagerInstance.HasSessions(deviceID, identity.ID) {
			if perr := checkPresenceDevice(newDeviceInventory(), deviceID); perr != nil {
				if perr.Status == http.StatusServiceUnavailable {
					slog.Warn("presence device inventory unavailable", "device_id", deviceID, "error", perr.Message)
					return c.JSONPretty(http.StatusServiceUnavailable, APIResponse{Code: 503, Message: perr.Code}, "  ")
				}
				return c.JSONPretty(http.StatusNotFound, APIResponse{Code: 404, Message: perr.Code}, "  ")
			}
		}
	}
	occ, perr := presenceManagerInstance.acquireWithDefault(deviceID, *identity, mode, req.Takeover, clientIP(c), c.Request().UserAgent(), ttl, defaultLeaseFor(identity, mode))
	if perr != nil {
		return writePresenceError(c, perr)
	}
	return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok", Data: occ}, "  ")
}

// Releases the caller's presence session on a device.
//
// Request: none
// Response: APIResponse{code, message}
func presenceDeleteHandler(c echo.Context) error {
	deviceID := c.Param("device_id")
	identity, ok := identityFrom(c)
	if !ok {
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{Code: 500, Message: "identity unavailable"}, "  ")
	}
	sessionID := sessionPathSessionID(c)
	if sessionID != "" {
		_, owner, perr := presenceManagerInstance.ResolveSessionAccess(sessionID, deviceID, identity.ID)
		if perr != nil {
			if perr.Status == http.StatusForbidden {
				return writePresenceError(c, perr)
			}
			return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok"}, "  ")
		}
		// A shared-link viewer leaving must not end the applicant's session.
		if owner {
			presenceManagerInstance.Release(deviceID, sessionID)
		}
		return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok"}, "  ")
	}
	presenceManagerInstance.ReleaseByIdentity(deviceID, identity.ID)
	return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok"}, "  ")
}

// Returns the occupancy snapshot visible to the caller.
//
// Request: none
// Response: APIResponse{data: {devices: {<device_id>: Occupancy} = {"emulator-5554": {"device_id": "emulator-5554", "state": "free", "takeover": "none"}}}}
func presenceSnapshotHandler(c echo.Context) error {
	identity, ok := identityFrom(c)
	if !ok {
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{Code: 500, Message: "identity unavailable"}, "  ")
	}
	devices := map[string]Occupancy{}
	if presenceEnabled() {
		devices = presenceManagerInstance.Snapshot(&identity.Identity, "")
	}
	// Occupancy of hidden devices would leak their IDs, so drop them here even
	// though the API that acquires them already rejects the request.
	filter := deviceAccessFrom(c)
	for deviceID := range devices {
		if !filter.Allowed(deviceID) {
			delete(devices, deviceID)
		}
	}
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data:    map[string]any{"devices": devices},
	}, "  ")
}

// Acquires or renews presence for several devices in one call. Unknown devices
// reject the whole request with 404 and an inventory failure with 503 before
// any session is acquired.
//
// Request: JSON {devices: {<device_id>: {mode?, takeover?, ttl? (default 12h for API token/MCP control)}}}
// Response: APIResponse{data: {devices: {<device_id>: Occupancy} = {"emulator-5554": {"device_id": "emulator-5554", "state": "free", "takeover": "none"}}}}
func presenceBatchPutHandler(c echo.Context) error {
	identity, ok := identityFrom(c)
	if !ok {
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{Code: 500, Message: "identity unavailable"}, "  ")
	}
	var req presenceBatchRequest
	if err := c.Bind(&req); err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid request body: " + err.Error()}, "  ")
	}
	filter := deviceAccessFrom(c)
	// Validate every entry before acquiring anything: a rejected request must
	// not leave the devices iterated before the bad entry acquired. Map
	// iteration order would otherwise decide which devices stay occupied.
	type batchEntry struct {
		deviceID string
		mode     DeviceAccessMode
		takeover bool
		ttl      time.Duration
	}
	entries := make([]batchEntry, 0, len(req.Devices))
	for deviceID, entry := range req.Devices {
		if !filter.Allowed(deviceID) {
			continue
		}
		mode := entry.Mode
		if mode == "" {
			mode = AccessModeControl
		}
		if !mode.Valid() {
			return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid mode for " + deviceID}, "  ")
		}
		ttl, err := parseLeaseTTL(entry.TTL)
		if err != nil {
			return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid ttl for " + deviceID + ": " + err.Error()}, "  ")
		}
		entries = append(entries, batchEntry{deviceID: deviceID, mode: mode, takeover: entry.Takeover, ttl: ttl})
	}
	if presenceEnabled() {
		if !canOccupyDevice(&identity.Identity) {
			for _, entry := range entries {
				if entry.mode == AccessModeControl {
					return c.JSONPretty(http.StatusForbidden, APIResponse{
						Code:    http.StatusForbidden,
						Message: "nickname required to occupy devices",
					}, "  ")
				}
			}
		}
		// Resolve every new device before acquiring anything for the same reason:
		// one unknown ID must not leave the devices iterated before it occupied.
		inventory := newDeviceInventory()
		for _, entry := range entries {
			if clusterDeviceUnavailable(entry.deviceID) {
				if presenceManagerInstance.HasDeviceSessions(entry.deviceID) {
					presenceManagerInstance.ReleaseOfflineDevice(entry.deviceID)
				}
				return c.JSONPretty(http.StatusNotFound, APIResponse{Code: 404, Message: "device_not_found"}, "  ")
			}
			if presenceManagerInstance.HasSessions(entry.deviceID, identity.ID) {
				continue
			}
			if perr := checkPresenceDevice(inventory, entry.deviceID); perr != nil {
				if perr.Status == http.StatusServiceUnavailable {
					slog.Warn("presence device inventory unavailable", "device_id", entry.deviceID, "error", perr.Message)
					return c.JSONPretty(http.StatusServiceUnavailable, APIResponse{Code: 503, Message: perr.Code}, "  ")
				}
				return c.JSONPretty(http.StatusNotFound, APIResponse{Code: 404, Message: perr.Code}, "  ")
			}
		}
	}
	result := make(map[string]Occupancy, len(entries))
	for _, entry := range entries {
		occ, perr := presenceManagerInstance.acquireWithDefault(entry.deviceID, *identity, entry.mode, entry.takeover, clientIP(c), c.Request().UserAgent(), entry.ttl, defaultLeaseFor(identity, entry.mode))
		if perr != nil {
			result[entry.deviceID] = perr.Occupancy
			continue
		}
		result[entry.deviceID] = occ
	}
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data:    map[string]any{"devices": result},
	}, "  ")
}
