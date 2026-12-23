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

	argSessionID = "session_id"
	argMode      = "mode"
	argTakeover  = "takeover"
	argTTL       = "ttl"

	// mcpRemote and mcpUA label sessions created by MCP clients in occupancy
	// listings.
	mcpRemote = "mcp"
	mcpUA     = "mcp"
)

// mcpSessionContext is the validated session carried through tool handlers.
type mcpSessionContext struct {
	SessionID string
	DeviceID  string
	Mode      DeviceAccessMode
}

type mcpSessionContextKey struct{}

// mcpToolGate classifies registered tools so the session middleware can apply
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
	g.skip[tool.Name] = tool.Name == toolAcquireDevice || tool.Name == toolReleaseDevice || tool.Name == "list_devices"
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

// middleware validates the explicit session_id argument for every device tool
// and enforces the read-only session rules.
func (g *mcpToolGate) middleware() server.ToolHandlerMiddleware {
	return func(next server.ToolHandlerFunc) server.ToolHandlerFunc {
		return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			if g.isSkipped(req.Params.Name) {
				return next(ctx, req)
			}
			sessionID, _ := req.GetArguments()[argSessionID].(string)
			if sessionID == "" {
				return mcpPresenceErrorResult(&PresenceError{
					Status:    http.StatusBadRequest,
					Code:      "session_required",
					Message:   "missing session_id argument; call acquire_device first",
					Occupancy: freeOccupancy(""),
				}), nil
			}
			identity := mcpIdentityFromContext(ctx)
			if identity == nil {
				return mcpPresenceErrorResult(&PresenceError{
					Status:    http.StatusUnauthorized,
					Code:      "identity_required",
					Message:   "identity required",
					Occupancy: freeOccupancy(""),
				}), nil
			}
			deviceID, mode, perr := presenceManagerInstance.ResolveSessionDevice(sessionID, identity.ID)
			if perr != nil {
				return mcpPresenceErrorResult(perr), nil
			}
			if filter := deviceFilterFromContext(ctx); filter != nil && !filter.Allowed(deviceID) {
				return mcp.NewToolResultError(fmt.Sprintf("device %q is not allowed", deviceID)), nil
			}
			control := !g.isReadOnly(req.Params.Name)
			if control && (mode == AccessModeReadOnly || isObserverIdentity(&identity.Identity)) {
				occ := presenceManagerInstance.Occupancy(deviceID, &identity.Identity, sessionID)
				return mcpPresenceErrorResult(&PresenceError{
					Status:    http.StatusForbidden,
					Code:      "readonly",
					Message:   "read-only session cannot control the device",
					Occupancy: occ,
				}), nil
			}
			ctx = context.WithValue(ctx, mcpSessionContextKey{}, mcpSessionContext{
				SessionID: sessionID,
				DeviceID:  deviceID,
				Mode:      mode,
			})
			return next(ctx, req)
		}
	}
}

// freeOccupancy is the no-op occupancy reported when the caller has no session.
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

// mcpPresenceErrorResult converts a presence error into a structured tool error
// so agents can react to device_busy / readonly / preempted / session errors.
func mcpPresenceErrorResult(err *PresenceError) *mcp.CallToolResult {
	payload := map[string]any{
		"code":      err.Code,
		"message":   err.Message,
		"occupancy": err.Occupancy,
	}
	if err.Occupancy.Notice != nil {
		payload["reason"] = err.Occupancy.Notice.Reason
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
	if identity == nil {
		return mcpPresenceErrorResult(&PresenceError{
			Status:    http.StatusUnauthorized,
			Code:      "identity_required",
			Message:   "identity required",
			Occupancy: freeOccupancy(deviceID),
		}), nil
	}
	cfg := getAccessConfig().Presence
	if mode == AccessModeControl && isObserverIdentity(&identity.Identity) {
		return mcpPresenceErrorResult(&PresenceError{
			Status:    http.StatusForbidden,
			Code:      "readonly",
			Message:   "observer role cannot control the device",
			Occupancy: freeOccupancy(deviceID),
		}), nil
	}
	if cfg.Enabled && mode == AccessModeControl && !canOccupyDevice(&identity.Identity) {
		return mcpPresenceErrorResult(&PresenceError{
			Status:    http.StatusForbidden,
			Code:      "nickname_required",
			Message:   "nickname required to occupy devices",
			Occupancy: freeOccupancy(deviceID),
		}), nil
	}
	if filter := deviceFilterFromContext(ctx); filter != nil && !filter.Allowed(deviceID) {
		return mcp.NewToolResultError(fmt.Sprintf("device %q is not allowed", deviceID)), nil
	}
	takeover, _ := req.GetArguments()[argTakeover].(bool)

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

	if cfg.Enabled {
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
		if !presenceManagerInstance.HasSessions(deviceID, identity.ID) {
			if perr := checkPresenceDevice(newDeviceInventory(), deviceID); perr != nil {
				return mcpPresenceErrorResult(perr), nil
			}
		}
	}
	occ, perr := presenceManagerInstance.acquireWithDefault(deviceID, *identity, mode, takeover, mcpRemote, mcpUA, ttl, defaultLeaseFor(identity, mode))
	if perr != nil {
		return mcpPresenceErrorResult(perr), nil
	}
	return mcp.NewToolResultJSON(occ)
}

func mcpReleaseDeviceHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	sessionID, ok := req.GetArguments()[argSessionID].(string)
	if !ok || sessionID == "" {
		return nil, fmt.Errorf("missing or invalid %s argument", argSessionID)
	}
	identity := mcpIdentityFromContext(ctx)
	if identity != nil {
		deviceID, _, perr := presenceManagerInstance.ResolveSessionDevice(sessionID, identity.ID)
		if perr == nil {
			presenceManagerInstance.releaseWithReason(deviceID, sessionID, SessionEndReleased, nil)
		} else if perr.Status != http.StatusNotFound && perr.Status != http.StatusGone {
			return mcpPresenceErrorResult(perr), nil
		}
	}
	return mcp.NewToolResultJSON(map[string]any{
		"session_id": sessionID,
		"released":   true,
	})
}

// registerMCPPresenceTools adds the explicit acquire/release tools. They bypass
// the session middleware because they implement its semantics themselves.
func registerMCPPresenceTools(
	addTool func(mcp.Tool, server.ToolHandlerFunc),
	deviceIDOption func() mcp.ToolOption,
	sessionIDOption func() mcp.ToolOption,
) {
	addTool(mcp.NewTool(toolAcquireDevice,
		mcp.WithDescription("Acquires the device session used by every other device tool. Returns the occupancy with a session_id (s-...); pass that session_id to all other device tools. Control tools fail with device_busy when another user holds the device; admin tokens may take over the current controller under the admin and all takeover policies, while other identities may take over only when the takeover policy is all. An optional ttl (a duration string such as \"2h\", capped at 24h) sets an explicit lease: the session is not reaped for idleness before the lease expires, then the idle_timeout rule applies again; omitting ttl keeps the current lease."),
		deviceIDOption(),
		mcp.WithString(argMode,
			mcp.Enum(string(AccessModeControl), string(AccessModeReadOnly)),
			mcp.Description("control (default) acquires control, readonly joins as a read-only observer."),
		),
		mcp.WithBoolean(argTakeover,
			mcp.Description("Take the device over from the current controller. Honored for admin tokens when the takeover policy is admin or all, and for every identity when the takeover policy is all."),
		),
		mcp.WithString(argTTL,
			mcp.Description("Explicit lease for this session, as a Go duration string such as \"2h\" or \"30m\". Inside the lease the session survives idle_timeout; after it expires the idle rule applies again. Capped at 24h. Omit to keep the current lease."),
		),
	), mcpAcquireDeviceHandler)

	addTool(mcp.NewTool(toolReleaseDevice,
		mcp.WithDescription("Releases a device session acquired with acquire_device, ending it and closing its streams and event subscribers."),
		sessionIDOption(),
	), mcpReleaseDeviceHandler)
}
