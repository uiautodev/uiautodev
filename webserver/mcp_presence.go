package webserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

const (
	toolAcquireDevice = "acquire_device"
	toolReleaseDevice = "release_device"

	argMode     = "mode"
	argTakeover = "takeover"
	argTTL      = "ttl"

	// mcpRemote and mcpUA label sessions created by MCP clients in occupancy
	// listings.
	mcpRemote = "mcp"
	mcpUA     = "mcp"
)

// mcpToolGate classifies registered tools so the presence middleware can apply
// the same read/control rules as the HTTP API.
type mcpToolGate struct {
	mu       sync.RWMutex
	readOnly map[string]bool
	skip     map[string]bool
}

func newMCPToolGate() *mcpToolGate {
	return &mcpToolGate{
		readOnly: make(map[string]bool),
		skip:     make(map[string]bool),
	}
}

// register records the annotations of a tool added to the MCP server.
func (g *mcpToolGate) register(tool mcp.Tool) {
	readOnly := tool.Annotations.ReadOnlyHint != nil && *tool.Annotations.ReadOnlyHint
	g.mu.Lock()
	defer g.mu.Unlock()
	g.readOnly[tool.Name] = readOnly
	g.skip[tool.Name] = tool.Name == toolAcquireDevice || tool.Name == toolReleaseDevice
}

func (g *mcpToolGate) isReadOnly(name string) bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.readOnly[name]
}

func (g *mcpToolGate) isSkipped(name string) bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.skip[name]
}

// middleware enforces device presence for every tool that operates on a device.
func (g *mcpToolGate) middleware() server.ToolHandlerMiddleware {
	return func(next server.ToolHandlerFunc) server.ToolHandlerFunc {
		return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			deviceID, _ := req.GetArguments()[argDeviceID].(string)
			if deviceID != "" && !deviceFilterFromContext(ctx).Allowed(deviceID) {
				return mcp.NewToolResultError(fmt.Sprintf("device %q is not allowed", deviceID)), nil
			}
			if deviceID == "" || g.isSkipped(req.Params.Name) {
				return next(ctx, req)
			}
			control := !g.isReadOnly(req.Params.Name)
			if identity := mcpIdentityFromContext(ctx); control && identity != nil && isObserverIdentity(&identity.Identity) {
				return mcpPresenceErrorResult(&PresenceError{
					Status:    http.StatusForbidden,
					Code:      "readonly",
					Message:   "observer role cannot control the device",
					Occupancy: freeOccupancy(deviceID),
				}), nil
			}
			if _, perr := mcpEnsureDeviceSession(ctx, deviceID, control); perr != nil {
				return mcpPresenceErrorResult(perr), nil
			}
			return next(ctx, req)
		}
	}
}

// freeOccupancy is the no-op occupancy reported when presence management is
// disabled or the caller has no identity.
func freeOccupancy(deviceID string) Occupancy {
	cfg := getAccessConfig().Presence
	return Occupancy{
		DeviceID:   deviceID,
		State:      OccupancyFree,
		Takeover:   cfg.Takeover,
		Policy:     cfg.Takeover,
		CanObserve: cfg.AllowObservers,
	}
}

// mcpEnsureDeviceSession acquires or refreshes a session for an implicit MCP
// tool call. Explicit acquisition is handled by mcpAcquireDeviceHandler because
// it may take a device over.
func mcpEnsureDeviceSession(ctx context.Context, deviceID string, control bool) (Occupancy, *PresenceError) {
	cfg := getAccessConfig().Presence
	if !cfg.Enabled {
		return freeOccupancy(deviceID), nil
	}
	identity := mcpIdentityFromContext(ctx)
	if identity == nil {
		return freeOccupancy(deviceID), nil
	}

	if clusterDeviceUnavailable(deviceID) {
		if presenceManagerInstance.HasDeviceSessions(deviceID) {
			presenceManagerInstance.ReleaseOfflineDevice(deviceID)
		}
		return freeOccupancy(deviceID), &PresenceError{
			Status:    http.StatusNotFound,
			Code:      "device_not_found",
			Message:   "device not found",
			Occupancy: freeOccupancy(deviceID),
		}
	}

	if notice := presenceManagerInstance.Eviction(deviceID, identity.SessionID); notice != nil {
		occ := presenceManagerInstance.Occupancy(deviceID, &identity.Identity, identity.SessionID)
		occ.State = OccupancyPreempted
		occ.Notice = notice
		return occ, &PresenceError{
			Status:    http.StatusConflict,
			Code:      "preempted",
			Message:   "device session was preempted",
			Occupancy: occ,
		}
	}

	if _, hasSession := presenceManagerInstance.Mode(deviceID, identity.SessionID); !hasSession {
		if perr := checkPresenceDevice(newDeviceInventory(), deviceID); perr != nil {
			return perr.Occupancy, perr
		}
	}

	if !control {
		return presenceManagerInstance.AcquireAuto(deviceID, *identity, mcpRemote, mcpUA)
	}

	if mode, ok := presenceManagerInstance.Mode(deviceID, identity.SessionID); ok && mode == AccessModeReadOnly {
		if !isAdminIdentity(&identity.Identity) {
			occ := presenceManagerInstance.Occupancy(deviceID, &identity.Identity, identity.SessionID)
			return occ, &PresenceError{
				Status:    http.StatusForbidden,
				Code:      "readonly",
				Message:   "read-only session cannot control the device",
				Occupancy: occ,
			}
		}
		// An admin token that joined as an observer may upgrade to control.
		// Whether that takes over another controller still depends on the
		// takeover policy.
		return presenceManagerInstance.Acquire(deviceID, *identity, AccessModeControl, canTakeover(&identity.Identity, cfg), mcpRemote, mcpUA)
	}
	return presenceManagerInstance.Acquire(deviceID, *identity, AccessModeControl, canAutoTakeover(&identity.Identity, cfg), mcpRemote, mcpUA)
}

// mcpPresenceErrorResult converts a presence error into a structured tool error
// so agents can react to device_busy / readonly / preempted.
func mcpPresenceErrorResult(err *PresenceError) *mcp.CallToolResult {
	payload := map[string]any{
		"code":      err.Code,
		"message":   err.Message,
		"occupancy": err.Occupancy,
	}
	data, marshalErr := json.Marshal(payload)
	if marshalErr != nil {
		return mcp.NewToolResultError(err.Code)
	}
	return mcp.NewToolResultError(string(data))
}

func mcpAcquireDeviceHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	deviceID, ok := req.GetArguments()[argDeviceID].(string)
	if !ok || deviceID == "" {
		return nil, fmt.Errorf("missing or invalid %s argument", argDeviceID)
	}

	mode := AccessModeControl
	if raw, ok := req.GetArguments()[argMode].(string); ok && raw != "" {
		mode = DeviceAccessMode(raw)
		if !mode.Valid() {
			return nil, fmt.Errorf("invalid mode %q, valid values: control, readonly", raw)
		}
	}
	identity := mcpIdentityFromContext(ctx)
	if mode == AccessModeControl && identity != nil && isObserverIdentity(&identity.Identity) {
		return mcpPresenceErrorResult(&PresenceError{
			Status:    http.StatusForbidden,
			Code:      "readonly",
			Message:   "observer role cannot control the device",
			Occupancy: freeOccupancy(deviceID),
		}), nil
	}
	if mode == AccessModeControl && !canOccupyDevice(&identity.Identity) {
		return mcpPresenceErrorResult(&PresenceError{
			Status:    http.StatusForbidden,
			Code:      "nickname_required",
			Message:   "nickname required to occupy devices",
			Occupancy: freeOccupancy(deviceID),
		}), nil
	}
	takeover, _ := req.GetArguments()[argTakeover].(bool)

	// The lease ttl is optional and shared with the HTTP presence API: a Go
	// duration string such as "2h". Omitting it applies defaultLeaseTTL to an
	// API token/MCP control session that never had a lease and keeps an
	// existing lease unchanged; read-only acquisitions get no default lease.
	var ttl time.Duration
	if raw, ok := req.GetArguments()[argTTL]; ok {
		text, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("%s must be a duration string such as \"2h\"", argTTL)
		}
		parsed, err := parseLeaseTTL(text)
		if err != nil {
			return nil, fmt.Errorf("invalid %s: %v", argTTL, err)
		}
		ttl = parsed
	}

	if identity == nil || !getAccessConfig().Presence.Enabled {
		return mcp.NewToolResultJSON(freeOccupancy(deviceID))
	}

	if clusterDeviceUnavailable(deviceID) {
		if presenceManagerInstance.HasDeviceSessions(deviceID) {
			presenceManagerInstance.ReleaseOfflineDevice(deviceID)
		}
		return mcpPresenceErrorResult(&PresenceError{
			Status:    http.StatusNotFound,
			Code:      "device_not_found",
			Message:   "device not found",
			Occupancy: freeOccupancy(deviceID),
		}), nil
	}

	if _, hasSession := presenceManagerInstance.Mode(deviceID, identity.SessionID); !hasSession {
		if perr := checkPresenceDevice(newDeviceInventory(), deviceID); perr != nil {
			return mcpPresenceErrorResult(perr), nil
		}
	}
	occ, perr := presenceManagerInstance.acquireWithDefault(deviceID, *identity, mode, takeover, mcpRemote, mcpUA, ttl, defaultLeaseFor(identity, mode))
	if perr != nil {
		return mcpPresenceErrorResult(perr), nil
	}
	return mcp.NewToolResultJSON(occ)
}

func mcpReleaseDeviceHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	deviceID, ok := req.GetArguments()[argDeviceID].(string)
	if !ok || deviceID == "" {
		return nil, fmt.Errorf("missing or invalid %s argument", argDeviceID)
	}
	if identity := mcpIdentityFromContext(ctx); identity != nil {
		presenceManagerInstance.Release(deviceID, identity.SessionID)
	}
	return mcp.NewToolResultJSON(map[string]any{
		"device_id": deviceID,
		"released":  true,
	})
}

// registerMCPPresenceTools adds the explicit acquire/release tools. They bypass
// the presence middleware because they implement its semantics themselves.
func registerMCPPresenceTools(
	addTool func(mcp.Tool, server.ToolHandlerFunc),
	deviceIDOption func() mcp.ToolOption,
) {
	addTool(mcp.NewTool(toolAcquireDevice,
		mcp.WithDescription("Acquires a device for this MCP session before controlling it. Control tools fail with device_busy when another user holds the device; admin tokens may take over the current controller under the admin and all takeover policies, while other identities may take over only when the takeover policy is all. Read-only tools acquire automatically, so call this explicitly when you need control or want to observe a busy device. An optional ttl (a duration string such as \"2h\", capped at 24h, default 12h for API token/MCP control) sets an explicit lease: the session is not reaped for idleness before the lease expires, then the idle_timeout rule applies again; omitting ttl applies the default 12h lease to an API token/MCP control session that has never had a lease and keeps an existing lease unchanged (an expired lease falls back to the idle rule, not to 12h); read-only acquisitions get no default lease."),
		deviceIDOption(),
		mcp.WithString(argMode,
			mcp.Enum(string(AccessModeControl), string(AccessModeReadOnly)),
			mcp.Description("control (default) acquires control, readonly joins as a read-only observer."),
		),
		mcp.WithBoolean(argTakeover,
			mcp.Description("Take the device over from the current controller. Honored for admin tokens when the takeover policy is admin or all, and for every identity when the takeover policy is all."),
		),
		mcp.WithString(argTTL,
			mcp.Description("Explicit lease for this session, as a Go duration string such as \"2h\" or \"30m\". Inside the lease the session survives idle_timeout; after it expires the idle rule applies again. Capped at 24h. Omit to use the default 12h lease for an API token/MCP control session that has never had a lease; existing leases are kept (an expired lease falls back to the idle rule, not to 12h) and read-only acquisitions get no default lease."),
		),
	), mcpAcquireDeviceHandler)

	addTool(mcp.NewTool(toolReleaseDevice,
		mcp.WithDescription("Releases this MCP session's claim on a device so it can be used by others or released after the grace period."),
		deviceIDOption(),
	), mcpReleaseDeviceHandler)
}
