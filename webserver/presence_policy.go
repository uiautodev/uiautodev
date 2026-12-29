package webserver

// isAdminIdentity reports whether the caller is an API token with the admin
// role. Browser, proxy and anonymous identities are never admins because only
// API tokens carry a role.
func isAdminIdentity(identity *Identity) bool {
	return identity != nil && identity.TokenRole == TokenRoleAdmin
}

// isObserverIdentity reports whether the caller has the read-only observer
// role. Observer users and tokens may view a device but never control it,
// regardless of the takeover policy.
func isObserverIdentity(identity *Identity) bool {
	return identity != nil && identity.TokenRole == TokenRoleObserver
}

// canOccupyDevice reports whether the identity may hold a control session.
// Anonymous callers must pick a nickname first (the web UI gates them and the
// API rejects the acquire); unknown callers without a name cannot occupy
// devices. Read-only observation does not require a nickname so the read-only
// embed view keeps working.
func canOccupyDevice(identity *Identity) bool {
	if identity == nil {
		return false
	}
	return !identity.Anonymous || identity.Nickname != ""
}

// canTakeover reports whether the caller may take over a device in use. The
// takeover policy decides between no takeover, admin tokens only, or every
// identity.
func canTakeover(identity *Identity, cfg PresenceAccessConfig) bool {
	if identity == nil || isObserverIdentity(identity) || !canOccupyDevice(identity) {
		return false
	}
	switch cfg.Takeover {
	case TakeoverAll:
		return true
	case TakeoverAdmin:
		return isAdminIdentity(identity)
	default:
		return false
	}
}

// canAutoTakeover reports whether a control request may silently take over the
// current controller. Only admin tokens do that; other identities must send an
// explicit takeover request.
func canAutoTakeover(identity *Identity, cfg PresenceAccessConfig) bool {
	return isAdminIdentity(identity) && canTakeover(identity, cfg)
}

// tokenRoleAllowsControl reports whether an API token may drive a device. Only
// admin and user tokens qualify; observer tokens stay on the local read-only
// path so the peer mode header can never upgrade them to control.
func tokenRoleAllowsControl(role TokenRole) bool {
	return role == TokenRoleAdmin || role == TokenRoleUser
}
