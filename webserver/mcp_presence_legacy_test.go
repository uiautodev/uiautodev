package webserver

import (
	"context"
)

// mcpEnsureDeviceSession is a legacy test helper kept for older MCP presence
// tests; production tools now require an explicit session_id argument.
func mcpEnsureDeviceSession(ctx context.Context, deviceID string, control bool) (Occupancy, *PresenceError) {
	identity := mcpIdentityFromContext(ctx)
	if identity == nil {
		return freeOccupancy(deviceID), nil
	}
	if !getAccessConfig().Presence.Enabled {
		return freeOccupancy(deviceID), nil
	}
	cfg := getAccessConfig().Presence
	if control {
		if isObserverIdentity(&identity.Identity) {
			return presenceManagerInstance.Occupancy(deviceID, &identity.Identity, ""), &PresenceError{Status: 403, Code: "readonly", Message: "observer role is read-only"}
		}
		if !canOccupyDevice(&identity.Identity) {
			return presenceManagerInstance.Occupancy(deviceID, &identity.Identity, ""), &PresenceError{Status: 403, Code: "nickname_required", Message: "nickname required to occupy devices"}
		}
		return presenceManagerInstance.acquire(deviceID, *identity, AccessModeControl, canAutoTakeover(&identity.Identity, cfg), mcpRemote, mcpUA, 0)
	}
	return presenceManagerInstance.acquire(deviceID, *identity, AccessModeReadOnly, false, mcpRemote, mcpUA, 0)
}
