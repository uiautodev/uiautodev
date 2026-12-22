package webserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/uiautodev/uiautodev/webserver/cluster"
)

func testIdentity(id, session string) requestIdentity {
	return requestIdentity{
		// A named anonymous browser: unnamed anonymous callers are rejected
		// from control occupancy and covered by dedicated tests.
		Identity:  Identity{ID: id, Name: id, Nickname: id, Anonymous: true},
		SessionID: session,
		Source:    AuthSourceAnonymous,
	}
}

func unnamedIdentity(id, session string) requestIdentity {
	return requestIdentity{
		Identity:  Identity{ID: id, Name: "Anonymous", Anonymous: true},
		SessionID: session,
		Source:    AuthSourceAnonymous,
	}
}

func newTestPresenceManager(t *testing.T) *PresenceManager {
	t.Helper()
	useTempConfig(t)
	manager := NewPresenceManager(nil)
	t.Cleanup(manager.Close)
	return manager
}

// useSyntheticDevices lets presence handler tests use device IDs that no real
// platform manager can enumerate. The unknown-device regression tests use the
// built-in demo platform instead and therefore keep the real inventory check.
func useSyntheticDevices(t *testing.T) {
	t.Helper()
	previous := inventoryLookup
	inventoryLookup = func(*deviceInventory, string) (bool, error) { return true, nil }
	t.Cleanup(func() { inventoryLookup = previous })
}

func TestPresenceSameIdentitySharesDevice(t *testing.T) {
	manager := newTestPresenceManager(t)
	first := testIdentity("anon:abc", "sess-1")
	second := testIdentity("anon:abc", "sess-2")

	occ, err := manager.Acquire("a-1", first, AccessModeControl, false, "127.0.0.1", "ua")
	if err != nil {
		t.Fatalf("first acquire failed: %v", err)
	}
	if occ.State != OccupancyMine {
		t.Fatalf("expected mine, got %s", occ.State)
	}
	occ, err = manager.Acquire("a-1", second, AccessModeControl, false, "127.0.0.1", "ua")
	if err != nil {
		t.Fatalf("second acquire failed: %v", err)
	}
	if occ.State != OccupancyShared {
		t.Fatalf("expected shared, got %s", occ.State)
	}
	if len(occ.Occupants) != 1 || occ.Occupants[0].Sessions != 2 {
		t.Fatalf("expected one occupant with two sessions: %+v", occ.Occupants)
	}
}

func TestOccupancyJSONKeepsDeprecatedPolicyAlias(t *testing.T) {
	manager := newTestPresenceManager(t)
	occ, perr := manager.Acquire("a-alias", testIdentity("anon:alias", "sess-alias"), AccessModeControl, false, "ip", "ua")
	if perr != nil {
		t.Fatalf("acquire failed: %+v", perr)
	}
	if occ.Policy != occ.Takeover {
		t.Fatalf("policy alias %q must mirror takeover %q", occ.Policy, occ.Takeover)
	}
	data, err := json.Marshal(occ)
	if err != nil {
		t.Fatalf("marshal occupancy: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("decode occupancy: %v", err)
	}
	if raw["policy"] != string(occ.Takeover) {
		t.Fatalf("deprecated policy alias missing or wrong: %s", data)
	}
	if raw["policy"] != raw["takeover"] {
		t.Fatalf("policy alias must equal takeover: %s", data)
	}
}

func TestPresenceAdminTokenTakeover(t *testing.T) {
	manager := newTestPresenceManager(t)
	alice := testIdentity("anon:alice", "sess-a")
	admin := testIdentity("token:admin", "sess-admin")
	admin.TokenRole = TokenRoleAdmin
	admin.Source = AuthSourceToken

	if _, err := manager.Acquire("a-1", alice, AccessModeControl, false, "ip", "ua"); err != nil {
		t.Fatalf("alice acquire failed: %v", err)
	}

	occ, err := manager.Acquire("a-1", admin, AccessModeControl, false, "ip", "ua")
	if err == nil {
		t.Fatalf("expected device_busy")
	}
	if err.Status != http.StatusLocked || err.Code != "device_busy" {
		t.Fatalf("unexpected error: %+v", err)
	}
	if !occ.CanTakeover {
		t.Fatalf("expected admin token to be offered takeover under all takeover policy")
	}

	occ, err = manager.Acquire("a-1", admin, AccessModeControl, true, "ip", "ua")
	if err != nil {
		t.Fatalf("admin takeover failed: %v", err)
	}
	if occ.State != OccupancyMine || !occ.Mine {
		t.Fatalf("expected admin to own the device, got %+v", occ)
	}

	notice := manager.Eviction("a-1", alice.SessionID)
	if notice == nil {
		t.Fatalf("expected an eviction notice for alice")
	}
	if notice.By.ID != admin.ID {
		t.Fatalf("unexpected takeover identity: %s", notice.By.ID)
	}
	occ = manager.Occupancy("a-1", &alice.Identity, alice.SessionID)
	if occ.State != OccupancyPreempted {
		t.Fatalf("expected preempted state, got %s", occ.State)
	}
}

func TestPresenceAdminTakeoverPolicyAllowsOnlyAdminTakeover(t *testing.T) {
	anonymous := testIdentity("anon:bob", "sess-bob")
	login := testIdentity("login:bob", "sess-login")
	login.Anonymous = false
	login.Source = AuthSourceLogin
	proxy := testIdentity("proxy:bob", "sess-proxy")
	proxy.Anonymous = false
	proxy.Source = AuthSourceProxy
	userToken := testIdentity("token:user", "sess-user")
	userToken.TokenRole = TokenRoleUser
	userToken.Source = AuthSourceToken
	adminToken := testIdentity("token:admin", "sess-admin")
	adminToken.TokenRole = TokenRoleAdmin
	adminToken.Source = AuthSourceToken

	cases := []struct {
		name     string
		deviceID string
		identity requestIdentity
		allowed  bool
	}{
		{name: "anonymous", deviceID: "a-anon", identity: anonymous},
		{name: "login", deviceID: "a-login", identity: login},
		{name: "proxy", deviceID: "a-proxy", identity: proxy},
		{name: "user token", deviceID: "a-user-token", identity: userToken},
		{name: "admin token", deviceID: "a-admin-token", identity: adminToken, allowed: true},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			manager := newTestPresenceManager(t)
			cfg := defaultAccessConfig()
			cfg.Presence.Takeover = TakeoverAdmin
			if _, err := setAccessConfig(cfg); err != nil {
				t.Fatalf("save config: %v", err)
			}
			owner := testIdentity("anon:alice", "sess-owner")
			if _, err := manager.Acquire(tt.deviceID, owner, AccessModeControl, false, "ip", "ua"); err != nil {
				t.Fatalf("owner acquire failed: %v", err)
			}

			occ, err := manager.Acquire(tt.deviceID, tt.identity, AccessModeControl, true, "ip", "ua")
			if tt.allowed {
				if err != nil {
					t.Fatalf("expected takeover, got %+v", err)
				}
				if !occ.Mine {
					t.Fatalf("expected %s to own the device, got %+v", tt.name, occ)
				}
				return
			}
			if err == nil || err.Code != "device_busy" {
				t.Fatalf("expected busy, got %+v", err)
			}
			if occ.CanTakeover {
				t.Fatalf("%s must not be offered takeover", tt.name)
			}
		})
	}
}

func TestPresenceAllTakeoverPolicyAllowsEveryIdentity(t *testing.T) {
	anonymous := testIdentity("anon:bob", "sess-bob")
	login := testIdentity("login:bob", "sess-login")
	login.Anonymous = false
	login.Source = AuthSourceLogin
	proxy := testIdentity("proxy:bob", "sess-proxy")
	proxy.Anonymous = false
	proxy.Source = AuthSourceProxy
	userToken := testIdentity("token:user", "sess-user")
	userToken.TokenRole = TokenRoleUser
	userToken.Source = AuthSourceToken

	cases := []struct {
		name     string
		deviceID string
		identity requestIdentity
	}{
		{name: "anonymous", deviceID: "a-anon", identity: anonymous},
		{name: "login", deviceID: "a-login", identity: login},
		{name: "proxy", deviceID: "a-proxy", identity: proxy},
		{name: "user token", deviceID: "a-user-token", identity: userToken},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			manager := newTestPresenceManager(t)
			cfg := defaultAccessConfig()
			cfg.Presence.Takeover = TakeoverAll
			if _, err := setAccessConfig(cfg); err != nil {
				t.Fatalf("save config: %v", err)
			}
			owner := testIdentity("anon:alice", "sess-owner")
			if _, err := manager.Acquire(tt.deviceID, owner, AccessModeControl, false, "ip", "ua"); err != nil {
				t.Fatalf("owner acquire failed: %v", err)
			}

			occ, err := manager.Acquire(tt.deviceID, tt.identity, AccessModeControl, false, "ip", "ua")
			if err == nil || err.Code != "device_busy" {
				t.Fatalf("expected busy without takeover, got %+v", err)
			}
			if !occ.CanTakeover {
				t.Fatalf("%s should be offered takeover under the all takeover policy", tt.name)
			}

			occ, err = manager.Acquire(tt.deviceID, tt.identity, AccessModeControl, true, "ip", "ua")
			if err != nil {
				t.Fatalf("%s takeover failed: %v", tt.name, err)
			}
			if !occ.Mine {
				t.Fatalf("expected %s to own the device, got %+v", tt.name, occ)
			}
		})
	}
}

// TestPresenceAllTakeoverPolicyRequiresExplicitTakeoverForNonAdmin guards the
// canAutoTakeover path: under `all`, non-admin control requests must still get
// 423 instead of silently taking over. Only an explicit takeover=true may
// preempt the current controller.
func TestPresenceAllTakeoverPolicyRequiresExplicitTakeoverForNonAdmin(t *testing.T) {
	useTempConfig(t)
	useSyntheticDevices(t)
	cfg := defaultAccessConfig()
	cfg.Presence.Takeover = TakeoverAll
	if _, err := setAccessConfig(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}
	e := CreateEchoServerWithConfig(ServerConfig{DisableDeviceListing: true})

	userToken, err := createAPIToken("all-explicit-user", TokenRoleUser)
	if err != nil {
		t.Fatalf("create user token: %v", err)
	}
	cases := []struct {
		name  string
		token string
	}{
		{name: "anonymous"},
		{name: "user token", token: userToken.Token},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			deviceID := "a-all-explicit-" + strings.ReplaceAll(tc.name, " ", "-")
			t.Cleanup(func() { presenceManagerInstance.ReleaseDevice(deviceID) })
			owner := testIdentity("anon:owner-"+deviceID, "sess-owner-"+deviceID)
			if _, perr := presenceManagerInstance.Acquire(deviceID, owner, AccessModeControl, false, "ip", "ua"); perr != nil {
				t.Fatalf("owner acquire failed: %+v", perr)
			}

			do := func(method, path, body string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(method, path, strings.NewReader(body))
				req.RemoteAddr = "198.51.100.7:4321"
				req.Header.Set("User-Agent", "all-explicit-"+tc.name)
				if body != "" {
					req.Header.Set("Content-Type", "application/json")
				}
				req.AddCookie(nicknameCookie("all-explicit"))
				if tc.token != "" {
					req.Header.Set("Authorization", "Bearer "+tc.token)
				}
				rec := httptest.NewRecorder()
				e.ServeHTTP(rec, req)
				return rec
			}

			blocked := do(http.MethodPost, "/api/v1/devices/"+deviceID+"/actions/tap", `{"x":1,"y":1}`)
			if blocked.Code != http.StatusLocked {
				t.Fatalf("implicit control must not auto take over, got %d %s", blocked.Code, blocked.Body.String())
			}
			var busy struct {
				Data Occupancy `json:"data"`
			}
			if err := json.Unmarshal(blocked.Body.Bytes(), &busy); err != nil {
				t.Fatalf("decode busy occupancy: %v", err)
			}
			if !busy.Data.CanTakeover {
				t.Fatalf("%s should be offered explicit takeover under all", tc.name)
			}

			taken := do(http.MethodPut, "/api/v1/devices/"+deviceID+"/presence", `{"mode":"control","takeover":true}`)
			if taken.Code != http.StatusOK {
				t.Fatalf("explicit takeover failed: %d %s", taken.Code, taken.Body.String())
			}
			if occ := decodeOccupancy(t, taken); !occ.Mine {
				t.Fatalf("expected %s to own the device, got %+v", tc.name, occ)
			}
		})
	}
}

func TestPresenceNoneTakeoverPolicyRejectsAdminTakeover(t *testing.T) {
	manager := newTestPresenceManager(t)
	cfg := defaultAccessConfig()
	cfg.Presence.Takeover = TakeoverNone
	if _, err := setAccessConfig(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}

	alice := testIdentity("anon:alice", "sess-a")
	admin := testIdentity("token:admin", "sess-admin")
	admin.TokenRole = TokenRoleAdmin
	admin.Source = AuthSourceToken
	if _, err := manager.Acquire("a-1", alice, AccessModeControl, false, "ip", "ua"); err != nil {
		t.Fatalf("alice acquire failed: %v", err)
	}
	occ, err := manager.Acquire("a-1", admin, AccessModeControl, true, "ip", "ua")
	if err == nil || err.Code != "device_busy" {
		t.Fatalf("expected busy, got %+v", err)
	}
	if occ.CanTakeover {
		t.Fatalf("none takeover policy must not offer takeover")
	}
}

func TestPresenceAdminTokenCannotTakeOverUnderNoneTakeoverPolicy(t *testing.T) {
	manager := newTestPresenceManager(t)
	cfg := defaultAccessConfig()
	cfg.Presence.Takeover = TakeoverNone
	if _, err := setAccessConfig(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}

	alice := testIdentity("anon:alice", "sess-a")
	admin := testIdentity("token:admin", "sess-admin")
	admin.TokenRole = TokenRoleAdmin
	admin.Source = AuthSourceToken

	if _, err := manager.Acquire("a-1", alice, AccessModeControl, false, "ip", "ua"); err != nil {
		t.Fatalf("alice acquire failed: %v", err)
	}

	occ, err := manager.Acquire("a-1", admin, AccessModeControl, false, "ip", "ua")
	if err == nil || err.Code != "device_busy" {
		t.Fatalf("expected busy without takeover, got %+v", err)
	}
	if occ.CanTakeover {
		t.Fatalf("none takeover policy must not offer takeover to admin tokens either")
	}

	occ, err = manager.Acquire("a-1", admin, AccessModeControl, true, "ip", "ua")
	if err == nil || err.Code != "device_busy" {
		t.Fatalf("expected busy for admin takeover under none takeover policy, got %+v", err)
	}
	if occ.Mine {
		t.Fatalf("admin must not own the device under none takeover policy, got %+v", occ)
	}
}

func TestPresenceUserTokenCannotTakeOverUnderAdminTakeoverPolicy(t *testing.T) {
	manager := newTestPresenceManager(t)
	cfg := defaultAccessConfig()
	cfg.Presence.Takeover = TakeoverAdmin
	if _, err := setAccessConfig(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}
	alice := testIdentity("anon:alice", "sess-a")
	user := testIdentity("token:user", "sess-user")
	user.TokenRole = TokenRoleUser
	user.Source = AuthSourceToken

	if _, err := manager.Acquire("a-1", alice, AccessModeControl, false, "ip", "ua"); err != nil {
		t.Fatalf("alice acquire failed: %v", err)
	}

	occ, err := manager.Acquire("a-1", user, AccessModeControl, true, "ip", "ua")
	if err == nil || err.Code != "device_busy" {
		t.Fatalf("expected busy, got %+v", err)
	}
	if occ.CanTakeover {
		t.Fatalf("user tokens must not be offered takeover under the admin policy")
	}

	occ, err = manager.Acquire("a-1", user, AccessModeReadOnly, false, "ip", "ua")
	if err != nil {
		t.Fatalf("user observer acquire failed: %v", err)
	}
	if occ.State != OccupancyReadOnly {
		t.Fatalf("expected readonly, got %s", occ.State)
	}
}

func TestPresenceObserverKeepsController(t *testing.T) {
	manager := newTestPresenceManager(t)
	alice := testIdentity("anon:alice", "sess-a")
	bob := testIdentity("anon:bob", "sess-b")

	if _, err := manager.Acquire("a-1", alice, AccessModeControl, false, "ip", "ua"); err != nil {
		t.Fatalf("alice acquire failed: %v", err)
	}
	occ, err := manager.Acquire("a-1", bob, AccessModeReadOnly, false, "ip", "ua")
	if err != nil {
		t.Fatalf("observer acquire failed: %v", err)
	}
	if occ.State != OccupancyReadOnly {
		t.Fatalf("expected readonly, got %s", occ.State)
	}
	if len(occ.Occupants) != 1 || occ.Occupants[0].ID != alice.ID {
		t.Fatalf("controller should be preserved: %+v", occ.Occupants)
	}
	if len(occ.Observers) != 1 || occ.Observers[0].ID != bob.ID {
		t.Fatalf("observer missing: %+v", occ.Observers)
	}

	// Takeover removes controllers but keeps observers.
	admin := testIdentity("token:admin", "sess-admin")
	admin.TokenRole = TokenRoleAdmin
	admin.Source = AuthSourceToken
	if _, err := manager.Acquire("a-1", admin, AccessModeControl, true, "ip", "ua"); err != nil {
		t.Fatalf("takeover failed: %v", err)
	}
	if notice := manager.Eviction("a-1", bob.SessionID); notice != nil {
		t.Fatalf("observer must not be evicted")
	}
	if mode, ok := manager.Mode("a-1", bob.SessionID); !ok || mode != AccessModeReadOnly {
		t.Fatalf("observer session should survive takeover")
	}
}

func TestPresenceObserversDisabled(t *testing.T) {
	manager := newTestPresenceManager(t)
	cfg := defaultAccessConfig()
	cfg.Presence.AllowObservers = false
	if _, err := setAccessConfig(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}

	alice := testIdentity("anon:alice", "sess-a")
	bob := testIdentity("anon:bob", "sess-b")
	if _, err := manager.Acquire("a-1", alice, AccessModeControl, false, "ip", "ua"); err != nil {
		t.Fatalf("alice acquire failed: %v", err)
	}
	if _, err := manager.Acquire("a-1", bob, AccessModeReadOnly, false, "ip", "ua"); err == nil || err.Code != "device_busy" {
		t.Fatalf("expected busy when observers are disabled, got %+v", err)
	}
	if _, err := manager.AcquireAuto("a-1", bob, "ip", "ua"); err == nil || err.Code != "device_busy" {
		t.Fatalf("auto acquire should fail when observers are disabled, got %+v", err)
	}

	// On a free device auto acquire still takes control.
	if _, err := manager.AcquireAuto("a-2", bob, "ip", "ua"); err != nil {
		t.Fatalf("auto acquire on free device failed: %v", err)
	}
}

// TestPresenceLeaseOutlivesIdleTimeout pins the lease semantics of ttl: inside
// the lease the sweeper must not reap a session even without a single request
// (idle_timeout alone would), and once the lease expires the plain idle rule
// takes over again.
func TestPresenceLeaseOutlivesIdleTimeout(t *testing.T) {
	manager := newTestPresenceManager(t)
	now := time.Now()
	manager.now = func() time.Time { return now }

	var released []string
	manager.onIdle = func(deviceID string) { released = append(released, deviceID) }

	cfg := defaultAccessConfig()
	cfg.Presence.IdleTimeout = IdleTimeout1m
	if _, err := setAccessConfig(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}

	alice := testIdentity("anon:alice", "sess-a")
	occ, err := manager.acquire("a-1", alice, AccessModeControl, false, "ip", "ua", 2*time.Hour)
	if err != nil {
		t.Fatalf("acquire with ttl failed: %v", err)
	}
	leaseUntil := now.Add(2 * time.Hour)
	if occ.ExpiresAt == nil || !occ.ExpiresAt.Equal(leaseUntil) {
		t.Fatalf("expected expires_at at the lease deadline, got %+v", occ.ExpiresAt)
	}

	// 90 seconds without any request: the idle rule alone would already reap
	// the session, the lease must keep it alive.
	manager.sweep(now.Add(90 * time.Second))
	if _, ok := manager.Mode("a-1", alice.SessionID); !ok {
		t.Fatalf("session was reaped inside its lease")
	}
	if len(released) != 0 {
		t.Fatalf("device released inside a lease: %v", released)
	}

	// The lease expired and lastSeen is two hours old, far past the idle
	// timeout, so the first sweep after the deadline reaps the session.
	later := leaseUntil.Add(time.Second)
	manager.now = func() time.Time { return later }
	manager.sweep(later)
	if _, ok := manager.Mode("a-1", alice.SessionID); ok {
		t.Fatalf("session must be reaped once its lease expired")
	}
	if len(released) != 1 || released[0] != "a-1" {
		t.Fatalf("expected a-1 release after the lease, got %v", released)
	}
}

// TestPresenceHeartbeatKeepsLeaseDeadline covers the interaction of ttl and
// heartbeats: a re-acquire without ttl must neither extend nor clear an
// existing lease, and after the lease expires the refreshed lastSeen buys
// exactly one idle_timeout window.
func TestPresenceHeartbeatKeepsLeaseDeadline(t *testing.T) {
	manager := newTestPresenceManager(t)
	now := time.Now()
	manager.now = func() time.Time { return now }

	var released []string
	manager.onIdle = func(deviceID string) { released = append(released, deviceID) }

	cfg := defaultAccessConfig()
	cfg.Presence.IdleTimeout = IdleTimeout1m
	if _, err := setAccessConfig(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}

	alice := testIdentity("anon:alice", "sess-a")
	leaseUntil := now.Add(30 * time.Minute)
	if _, err := manager.acquire("a-1", alice, AccessModeControl, false, "ip", "ua", 30*time.Minute); err != nil {
		t.Fatalf("acquire with ttl failed: %v", err)
	}

	// A heartbeat 20 minutes in refreshes lastSeen but must not move the lease.
	heart := now.Add(20 * time.Minute)
	manager.now = func() time.Time { return heart }
	occ, err := manager.Acquire("a-1", alice, AccessModeControl, false, "ip", "ua")
	if err != nil {
		t.Fatalf("heartbeat failed: %v", err)
	}
	if occ.ExpiresAt == nil || !occ.ExpiresAt.Equal(leaseUntil) {
		t.Fatalf("heartbeat must keep the lease deadline, got %+v", occ.ExpiresAt)
	}

	// After the lease expired, the same heartbeat keeps the session alive via
	// lastSeen: expires_at falls back to lastSeen + idle_timeout.
	afterLease := leaseUntil.Add(time.Minute)
	manager.now = func() time.Time { return afterLease }
	occ, err = manager.Acquire("a-1", alice, AccessModeControl, false, "ip", "ua")
	if err != nil {
		t.Fatalf("heartbeat after lease failed: %v", err)
	}
	if occ.ExpiresAt == nil || !occ.ExpiresAt.Equal(afterLease.Add(time.Minute)) {
		t.Fatalf("expected expires_at from the idle rule, got %+v", occ.ExpiresAt)
	}

	manager.sweep(afterLease.Add(30 * time.Second))
	if _, ok := manager.Mode("a-1", alice.SessionID); !ok {
		t.Fatalf("session reaped before its refreshed idle timeout")
	}
	manager.sweep(afterLease.Add(61 * time.Second))
	if _, ok := manager.Mode("a-1", alice.SessionID); ok {
		t.Fatalf("session must be reaped one idle timeout after the lease ended")
	}
	if len(released) != 1 || released[0] != "a-1" {
		t.Fatalf("expected one release after the idle window, got %v", released)
	}
}

// TestPresenceDefaultLeaseNotAppliedToExistingExpiredLease: the 12h API
// default only seeds a session that never had a lease. A heartbeat that omits
// ttl must not turn an expired explicit short lease into a fresh 12h lease;
// after expiry the session falls back to lastSeen + idle_timeout.
func TestPresenceDefaultLeaseNotAppliedToExistingExpiredLease(t *testing.T) {
	manager := newTestPresenceManager(t)
	now := time.Now()
	manager.now = func() time.Time { return now }

	cfg := defaultAccessConfig()
	cfg.Presence.IdleTimeout = IdleTimeout1m
	if _, err := setAccessConfig(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}

	alice := testIdentity("anon:alice", "sess-a")
	leaseUntil := now.Add(30 * time.Minute)
	if _, err := manager.acquireWithDefault("a-1", alice, AccessModeControl, false, "ip", "ua", 30*time.Minute, defaultLeaseTTL); err != nil {
		t.Fatalf("acquire with ttl failed: %v", err)
	}

	later := leaseUntil.Add(5 * time.Minute)
	manager.now = func() time.Time { return later }
	occ, err := manager.acquireWithDefault("a-1", alice, AccessModeControl, false, "ip", "ua", 0, defaultLeaseTTL)
	if err != nil {
		t.Fatalf("heartbeat failed: %v", err)
	}
	if occ.ExpiresAt == nil || !occ.ExpiresAt.Equal(later.Add(time.Minute)) {
		t.Fatalf("expired lease must fall back to idle rule, got %+v", occ.ExpiresAt)
	}
	if _, ok := manager.Mode("a-1", alice.SessionID); !ok {
		t.Fatalf("heartbeat should keep the session alive via lastSeen")
	}
	manager.sweep(later.Add(61 * time.Second))
	if _, ok := manager.Mode("a-1", alice.SessionID); ok {
		t.Fatalf("session must be reaped one idle timeout after the expired lease")
	}
}

// TestPresenceLeaseRenewedByExplicitTTL: passing ttl again moves the deadline;
// that is the only way to extend a lease.
func TestPresenceLeaseRenewedByExplicitTTL(t *testing.T) {
	manager := newTestPresenceManager(t)
	now := time.Now()
	manager.now = func() time.Time { return now }

	cfg := defaultAccessConfig()
	cfg.Presence.IdleTimeout = IdleTimeout1m
	if _, err := setAccessConfig(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}

	alice := testIdentity("anon:alice", "sess-a")
	if _, err := manager.acquire("a-1", alice, AccessModeControl, false, "ip", "ua", 10*time.Minute); err != nil {
		t.Fatalf("acquire with ttl failed: %v", err)
	}

	renewedAt := now.Add(5 * time.Minute)
	manager.now = func() time.Time { return renewedAt }
	occ, err := manager.acquire("a-1", alice, AccessModeControl, false, "ip", "ua", time.Hour)
	if err != nil {
		t.Fatalf("renew failed: %v", err)
	}
	if occ.ExpiresAt == nil || !occ.ExpiresAt.Equal(renewedAt.Add(time.Hour)) {
		t.Fatalf("expected the renewed lease deadline, got %+v", occ.ExpiresAt)
	}

	// The first lease would have expired at now+10m; the renewed one keeps the
	// session alive well past it.
	manager.sweep(now.Add(20 * time.Minute))
	if _, ok := manager.Mode("a-1", alice.SessionID); !ok {
		t.Fatalf("session reaped although its renewed lease is active")
	}
}

func TestPresenceIdleSweepReleasesDevice(t *testing.T) {
	manager := newTestPresenceManager(t)
	now := time.Now()
	manager.now = func() time.Time { return now }

	var released []string
	manager.onIdle = func(deviceID string) { released = append(released, deviceID) }

	cfg := defaultAccessConfig()
	cfg.Presence.IdleTimeout = IdleTimeout1m
	if _, err := setAccessConfig(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}

	alice := testIdentity("anon:alice", "sess-a")
	if _, err := manager.Acquire("a-1", alice, AccessModeControl, false, "ip", "ua"); err != nil {
		t.Fatalf("acquire failed: %v", err)
	}

	manager.sweep(now.Add(30 * time.Second))
	if len(released) != 0 {
		t.Fatalf("device released before idle timeout: %v", released)
	}

	later := now.Add(2 * time.Minute)
	manager.now = func() time.Time { return later }
	manager.sweep(later)
	if len(released) != 1 || released[0] != "a-1" {
		t.Fatalf("expected a-1 release, got %v", released)
	}
	if _, ok := manager.Mode("a-1", alice.SessionID); ok {
		t.Fatalf("session should be removed after idle sweep")
	}
}

func TestPresenceIdleSweepReleasesOnlyTimedOutOwner(t *testing.T) {
	manager := newTestPresenceManager(t)
	now := time.Now()
	manager.now = func() time.Time { return now }

	var released []string
	var owners []string
	manager.onIdle = func(deviceID string) { released = append(released, deviceID) }
	manager.onOwnerIdle = func(deviceID, identityID string) {
		owners = append(owners, deviceID+"|"+identityID)
	}

	cfg := defaultAccessConfig()
	cfg.Presence.IdleTimeout = IdleTimeout1m
	if _, err := setAccessConfig(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}

	alice := testIdentity("anon:alice", "sess-a")
	bob := testIdentity("anon:bob", "sess-b")
	if _, err := manager.Acquire("a-1", alice, AccessModeControl, false, "ip", "ua"); err != nil {
		t.Fatalf("alice acquire failed: %v", err)
	}

	later := now.Add(2 * time.Minute)
	manager.now = func() time.Time { return later }
	if _, err := manager.Acquire("a-1", bob, AccessModeReadOnly, false, "ip", "ua"); err != nil {
		t.Fatalf("bob observe failed: %v", err)
	}
	manager.sweep(later)

	if len(released) != 0 {
		t.Fatalf("observer keeps the device in use, got device releases %v", released)
	}
	if len(owners) != 1 || owners[0] != "a-1|anon:alice" {
		t.Fatalf("expected only alice's port to be released, got %v", owners)
	}
	if !manager.HasSessions("a-1", bob.Identity.ID) {
		t.Fatalf("observer session must survive the idle sweep")
	}
	if manager.HasSessions("a-1", alice.Identity.ID) {
		t.Fatalf("timed out identity must lose its session")
	}
}

func TestPresenceReleaseGrace(t *testing.T) {
	manager := newTestPresenceManager(t)
	now := time.Now()
	manager.now = func() time.Time { return now }

	var released []string
	manager.onIdle = func(deviceID string) { released = append(released, deviceID) }

	alice := testIdentity("anon:alice", "sess-a")
	if _, err := manager.Acquire("a-1", alice, AccessModeControl, false, "ip", "ua"); err != nil {
		t.Fatalf("acquire failed: %v", err)
	}
	manager.Release("a-1", alice.SessionID)

	// Fixed seconds instead of releaseGrace so a regression back to 30s fails
	// here: the device must still be held at 9s and released at 11s.
	manager.sweep(now.Add(9 * time.Second))
	if len(released) != 0 {
		t.Fatalf("device released inside the grace period")
	}

	// Rejoining inside the grace period cancels the release.
	rejoinAt := now.Add(5 * time.Second)
	manager.now = func() time.Time { return rejoinAt }
	if _, err := manager.Acquire("a-1", alice, AccessModeControl, false, "ip", "ua"); err != nil {
		t.Fatalf("re-acquire failed: %v", err)
	}
	manager.sweep(now.Add(40 * time.Second))
	if len(released) != 0 {
		t.Fatalf("release was not cancelled by rejoining")
	}

	// The grace period restarts on the next release and is only 10 seconds.
	releaseAt := now.Add(50 * time.Second)
	manager.now = func() time.Time { return releaseAt }
	manager.Release("a-1", alice.SessionID)
	manager.sweep(releaseAt.Add(9 * time.Second))
	if len(released) != 0 {
		t.Fatalf("device released too early: grace should restart from the last release")
	}
	manager.sweep(releaseAt.Add(11 * time.Second))
	if len(released) != 1 {
		t.Fatalf("expected one release after grace, got %v", released)
	}
}

// TestPresenceReleaseOwnerWithObserver covers a released user whose device is
// still observed by someone else: only the released identity's cached port is
// closed, and it is closed after the normal grace period instead of the eight
// hour cache fallback.
func TestPresenceReleaseOwnerWithObserver(t *testing.T) {
	dm := NewDeviceCacheManager()
	aliceItem, aliceDevice := newTestCacheItem(t, "a-1", "anon:alice", time.Now().Add(time.Hour))
	bobItem, bobDevice := newTestCacheItem(t, "a-1", "anon:bob", time.Now().Add(time.Hour))
	dm.cache.Store(deviceCacheKey("a-1", "anon:alice"), aliceItem)
	dm.cache.Store(deviceCacheKey("a-1", "anon:bob"), bobItem)

	manager := newTestPresenceManager(t)
	manager.onIdle = func(deviceID string) { dm.ReleaseDevice(deviceID) }
	manager.onOwnerIdle = func(deviceID, identityID string) {
		dm.ReleaseOwner(deviceID, identityID)
	}
	now := time.Now()
	manager.now = func() time.Time { return now }

	alice := testIdentity("anon:alice", "sess-a")
	bob := testIdentity("anon:bob", "sess-b")
	if _, err := manager.Acquire("a-1", alice, AccessModeControl, false, "ip", "ua"); err != nil {
		t.Fatalf("alice acquire failed: %v", err)
	}
	if _, err := manager.Acquire("a-1", bob, AccessModeReadOnly, false, "ip", "ua"); err != nil {
		t.Fatalf("bob observe failed: %v", err)
	}

	manager.Release("a-1", alice.SessionID)
	manager.sweep(now.Add(9 * time.Second))
	if aliceDevice.releases != 0 || bobDevice.releases != 0 {
		t.Fatalf("ports must stay open inside the grace period")
	}

	manager.sweep(now.Add(11 * time.Second))
	if aliceDevice.releases != 1 {
		t.Fatalf("released identity's port must close after the grace, got %d", aliceDevice.releases)
	}
	if bobDevice.releases != 0 {
		t.Fatalf("observer's port must stay open, got %d", bobDevice.releases)
	}
	if !manager.HasSessions("a-1", bob.Identity.ID) {
		t.Fatalf("observer session must survive the owner release")
	}
}

func TestPresenceTakeoverReleasesEvictedOwnerImmediately(t *testing.T) {
	dm := NewDeviceCacheManager()
	aliceItem, aliceDevice := newTestCacheItem(t, "a-1", "anon:alice", time.Now().Add(time.Hour))
	dm.cache.Store(deviceCacheKey("a-1", "anon:alice"), aliceItem)

	manager := newTestPresenceManager(t)
	manager.onOwnerIdle = func(deviceID, identityID string) {
		dm.ReleaseOwner(deviceID, identityID)
	}
	now := time.Now()
	manager.now = func() time.Time { return now }

	alice := testIdentity("anon:alice", "sess-a")
	admin := testIdentity("token:admin", "sess-admin")
	admin.TokenRole = TokenRoleAdmin
	admin.Source = AuthSourceToken
	if _, err := manager.Acquire("a-1", alice, AccessModeControl, false, "ip", "ua"); err != nil {
		t.Fatalf("alice acquire failed: %v", err)
	}
	if _, err := manager.Acquire("a-1", admin, AccessModeControl, true, "ip", "ua"); err != nil {
		t.Fatalf("admin takeover failed: %v", err)
	}

	if aliceDevice.releases != 1 {
		t.Fatalf("evicted owner's port must close immediately, got %d", aliceDevice.releases)
	}
	manager.sweep(now.Add(11 * time.Second))
	if aliceDevice.releases != 1 {
		t.Fatalf("evicted owner's port must close only once, got %d", aliceDevice.releases)
	}
	if !manager.HasSessions("a-1", admin.Identity.ID) {
		t.Fatalf("new controller session must survive")
	}
}

func TestPresenceOwnerReleaseCancelledByRejoin(t *testing.T) {
	dm := NewDeviceCacheManager()
	aliceItem, aliceDevice := newTestCacheItem(t, "a-1", "anon:alice", time.Now().Add(time.Hour))
	dm.cache.Store(deviceCacheKey("a-1", "anon:alice"), aliceItem)

	manager := newTestPresenceManager(t)
	manager.onOwnerIdle = func(deviceID, identityID string) {
		dm.ReleaseOwner(deviceID, identityID)
	}
	now := time.Now()
	manager.now = func() time.Time { return now }

	alice := testIdentity("anon:alice", "sess-a")
	if _, err := manager.Acquire("a-1", alice, AccessModeControl, false, "ip", "ua"); err != nil {
		t.Fatalf("acquire failed: %v", err)
	}
	manager.Release("a-1", alice.SessionID)

	manager.now = func() time.Time { return now.Add(5 * time.Second) }
	if _, err := manager.Acquire("a-1", alice, AccessModeControl, false, "ip", "ua"); err != nil {
		t.Fatalf("re-acquire failed: %v", err)
	}
	manager.sweep(now.Add(11 * time.Second))
	if aliceDevice.releases != 0 {
		t.Fatalf("rejoining inside the grace must keep the port, got %d releases", aliceDevice.releases)
	}
}

func TestPresenceHasSessions(t *testing.T) {
	manager := newTestPresenceManager(t)

	if manager.HasSessions("a-1", "anon:alice") {
		t.Fatalf("unknown device must not report sessions")
	}

	alice := testIdentity("anon:alice", "sess-a")
	if _, err := manager.Acquire("a-1", alice, AccessModeControl, false, "ip", "ua"); err != nil {
		t.Fatalf("acquire failed: %v", err)
	}
	if !manager.HasSessions("a-1", "anon:alice") {
		t.Fatalf("an occupied device must report its session")
	}
	if manager.HasSessions("a-1", "anon:bob") {
		t.Fatalf("another identity must not match alice's session")
	}

	manager.Release("a-1", alice.SessionID)
	if manager.HasSessions("a-1", "anon:alice") {
		t.Fatalf("the grace period is not a session")
	}
}

func TestPresenceEvictionExpires(t *testing.T) {
	manager := newTestPresenceManager(t)
	now := time.Now()
	manager.now = func() time.Time { return now }

	alice := testIdentity("anon:alice", "sess-a")
	admin := testIdentity("token:admin", "sess-admin")
	admin.TokenRole = TokenRoleAdmin
	admin.Source = AuthSourceToken
	if _, err := manager.Acquire("a-1", alice, AccessModeControl, false, "ip", "ua"); err != nil {
		t.Fatalf("acquire failed: %v", err)
	}
	if _, err := manager.Acquire("a-1", admin, AccessModeControl, true, "ip", "ua"); err != nil {
		t.Fatalf("takeover failed: %v", err)
	}
	if manager.Eviction("a-1", alice.SessionID) == nil {
		t.Fatalf("expected eviction notice")
	}

	later := now.Add(evictionTTL + time.Second)
	manager.now = func() time.Time { return later }
	manager.sweep(later)
	if manager.Eviction("a-1", alice.SessionID) != nil {
		t.Fatalf("eviction notice should expire")
	}
}

func TestPresenceHTTPFlow(t *testing.T) {
	useTempConfig(t)
	useSyntheticDevices(t)
	cfg := defaultAccessConfig()
	cfg.Presence.Takeover = TakeoverAdmin
	if _, err := setAccessConfig(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}
	e := CreateEchoServerWithConfig(ServerConfig{DisableDeviceListing: true})
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice("a-1") })

	request := func(method, path string, cookie *http.Cookie, body string, ua ...string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.RemoteAddr = "198.51.100.7:4321"
		if len(ua) > 0 {
			req.Header.Set("User-Agent", ua[0])
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		req.AddCookie(nicknameCookie("browser"))
		if cookie != nil {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}
	sessionCookie := func(rec *httptest.ResponseRecorder) *http.Cookie {
		for _, cookie := range rec.Result().Cookies() {
			if cookie.Name == sessionCookieName {
				return cookie
			}
		}
		return nil
	}
	tokenRequest := func(method, path, token, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.RemoteAddr = "198.51.100.7:4321"
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}

	// First client controls the device explicitly.
	first := request(http.MethodPut, "/api/v1/devices/a-1/presence", nil, `{"mode":"control"}`, "browser-a")
	alice := sessionCookie(first)
	if alice == nil {
		t.Fatalf("expected a session cookie")
	}
	if occ := decodeOccupancy(t, first); occ.State != OccupancyMine {
		t.Fatalf("expected alice to control the device, got %s", occ.State)
	}

	// A metadata edit is passive: it must not claim the device for a new user.
	second := request(http.MethodPut, "/api/v1/devices/a-1/meta", nil, `{"remark":"bob"}`, "browser-b")
	bob := sessionCookie(second)
	if bob == nil || bob.Value == alice.Value {
		t.Fatalf("expected a distinct session cookie")
	}
	passive := request(http.MethodGet, "/api/v1/presence", bob, "")
	if occ := decodeSnapshot(t, passive); occ.State != OccupancyBusy {
		t.Fatalf("metadata edit must not claim the device, got %s", occ.State)
	}

	// Reading device info is passive too: the device list fetches it in the
	// background for every local device and must not occupy them.
	request(http.MethodGet, "/api/v1/devices/a-1", bob, "")
	if occ := decodeSnapshot(t, request(http.MethodGet, "/api/v1/presence", bob, "")); occ.State != OccupancyBusy {
		t.Fatalf("device info read must not claim the device, got %s", occ.State)
	}

	// Reading device content makes bob an observer.
	request(http.MethodGet, "/api/v1/devices/a-1/apps", bob, "")
	if occ := decodeSnapshot(t, request(http.MethodGet, "/api/v1/presence", bob, "")); occ.State != OccupancyReadOnly {
		t.Fatalf("expected bob to observe, got %s", occ.State)
	}

	// Observers are read-only.
	denied := request(http.MethodPost, "/api/v1/devices/a-1/actions/tap", bob, `{"x":1,"y":1}`)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for observer control, got %d %s", denied.Code, denied.Body.String())
	}

	// A read request from an observer (for example the screen asking for its
	// window size) must not upgrade the session: AcquireAuto used to promote a
	// read-only session to control and let a read-only embed send input.
	request(http.MethodGet, "/api/v1/devices/a-1/window/size", bob, "")
	if occ := decodeSnapshot(t, request(http.MethodGet, "/api/v1/presence", bob, "")); occ.State != OccupancyReadOnly {
		t.Fatalf("observer was upgraded to control by a read request, got %s", occ.State)
	}

	// Without takeover, control is rejected with 423.
	blocked := request(http.MethodPut, "/api/v1/devices/a-1/presence", bob, `{"mode":"control"}`)
	if blocked.Code != http.StatusLocked {
		t.Fatalf("expected 423, got %d %s", blocked.Code, blocked.Body.String())
	}

	// Anonymous users cannot take over even when they ask explicitly.
	anonymousTakeover := request(http.MethodPut, "/api/v1/devices/a-1/presence", bob, `{"mode":"control","takeover":true}`)
	if anonymousTakeover.Code != http.StatusLocked {
		t.Fatalf("expected anonymous takeover to be rejected, got %d %s", anonymousTakeover.Code, anonymousTakeover.Body.String())
	}

	// An admin token can take over under the default all takeover policy.
	admin, err := createAPIToken("presence-admin", TokenRoleAdmin)
	if err != nil {
		t.Fatalf("create admin token: %v", err)
	}
	taken := tokenRequest(http.MethodPut, "/api/v1/devices/a-1/presence", admin.Token, `{"mode":"control","takeover":true}`)
	if taken.Code != http.StatusOK {
		t.Fatalf("expected admin takeover, got %d %s", taken.Code, taken.Body.String())
	}
	if occ := decodeOccupancy(t, taken); occ.State != OccupancyMine {
		t.Fatalf("expected admin to own the device, got %s", occ.State)
	}
	preempted := request(http.MethodGet, "/api/v1/devices/a-1/meta", alice, "")
	if preempted.Code != http.StatusConflict {
		t.Fatalf("expected 409 for preempted session, got %d %s", preempted.Code, preempted.Body.String())
	}
}

// decodeOccupancy extracts the occupancy payload from a single-device response.
func decodeOccupancy(t *testing.T, rec *httptest.ResponseRecorder) Occupancy {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected status %d: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Data Occupancy `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode occupancy: %v", err)
	}
	return body.Data
}

// TestPresencePutRejectsUnknownDevice guards the explicit presence endpoint
// against claims on a device that is not connected: a typo in the URL used to
// acquire an occupancy slot and make the UI report a successful acquisition.
func TestPresencePutRejectsUnknownDevice(t *testing.T) {
	useTempConfig(t)
	e := CreateEchoServerWithConfig(ServerConfig{DisableDeviceListing: true})
	t.Cleanup(func() {
		presenceManagerInstance.ReleaseDevice("d-demo")
		presenceManagerInstance.ReleaseDevice("d-missing")
	})

	put := func(deviceID string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPut, "/api/v1/devices/"+deviceID+"/presence", strings.NewReader(`{"mode":"control"}`))
		req.RemoteAddr = "198.51.100.9:4321"
		req.Header.Set("User-Agent", "unknown-device")
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(nicknameCookie("unknown-device"))
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}

	// The demo platform is always available and is enough to prove a real
	// device still acquires normally without touching adb or usbmuxd.
	if rec := put("d-demo"); rec.Code != http.StatusOK {
		t.Fatalf("demo device should be acquirable: %d %s", rec.Code, rec.Body.String())
	}

	// Device list and device page fire getDeviceInfo first. The passive path
	// must still reject unknown devices with 404 without creating a session.
	getReq := httptest.NewRequest(http.MethodGet, "/api/v1/devices/d-missing", nil)
	getReq.RemoteAddr = "198.51.100.9:4321"
	getReq.Header.Set("User-Agent", "unknown-device")
	getReq.AddCookie(nicknameCookie("unknown-device"))
	getRec := httptest.NewRecorder()
	e.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusNotFound {
		t.Fatalf("unknown device info must not be available, got %d %s", getRec.Code, getRec.Body.String())
	}
	if rec := put("d-missing"); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown device must not be acquirable, got %d %s", rec.Code, rec.Body.String())
	}
	if _, ok := presenceManagerInstance.Snapshot(nil, "")["d-missing"]; ok {
		t.Fatal("a rejected request must not leave a presence session behind")
	}
}

// TestPresencePutReportsInventoryFailure keeps a temporary adb/usbmuxd/hdc
// failure separate from a device that does not exist.
func TestPresencePutReportsInventoryFailure(t *testing.T) {
	useTempConfig(t)
	inventoryErr := errors.New("adb unavailable")
	previous := inventoryLookup
	inventoryLookup = func(*deviceInventory, string) (bool, error) { return false, inventoryErr }
	t.Cleanup(func() { inventoryLookup = previous })
	e := CreateEchoServerWithConfig(ServerConfig{DisableDeviceListing: true})
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice("d-demo") })

	req := httptest.NewRequest(http.MethodPut, "/api/v1/devices/d-demo/presence", strings.NewReader(`{"mode":"control"}`))
	req.RemoteAddr = "198.51.100.9:4321"
	req.Header.Set("User-Agent", "inventory-failure")
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(nicknameCookie("inventory-failure"))
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("an inventory failure must be reported as 503, got %d %s", rec.Code, rec.Body.String())
	}
	if _, ok := presenceManagerInstance.Snapshot(nil, "")["d-demo"]; ok {
		t.Fatal("an inventory failure must not acquire the device")
	}

	// Passive device-info reads must report the same inventory failure instead
	// of bypassing validation and returning stale data.
	infoReq := httptest.NewRequest(http.MethodGet, "/api/v1/devices/d-demo", nil)
	infoReq.RemoteAddr = "198.51.100.9:4321"
	infoReq.Header.Set("User-Agent", "inventory-failure-info")
	infoReq.AddCookie(nicknameCookie("inventory-failure-info"))
	infoRec := httptest.NewRecorder()
	e.ServeHTTP(infoRec, infoReq)
	if infoRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("a passive info read during an inventory failure must report 503, got %d %s", infoRec.Code, infoRec.Body.String())
	}
	if _, ok := presenceManagerInstance.Snapshot(nil, "")["d-demo"]; ok {
		t.Fatal("a failed passive info read must not acquire the device")
	}
}

// TestPresenceBatchPutRejectsUnknownDevice: a batch containing an unknown ID is
// rejected as a whole before the valid devices in it are acquired.
func TestPresenceBatchPutRejectsUnknownDevice(t *testing.T) {
	useTempConfig(t)
	e := CreateEchoServerWithConfig(ServerConfig{DisableDeviceListing: true})
	t.Cleanup(func() {
		presenceManagerInstance.ReleaseDevice("d-demo")
		presenceManagerInstance.ReleaseDevice("d-missing")
	})

	body := `{"devices":{"d-demo":{"mode":"control"},"d-missing":{"mode":"control"}}}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/presence", strings.NewReader(body))
	req.RemoteAddr = "198.51.100.9:4321"
	req.Header.Set("User-Agent", "unknown-batch-device")
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(nicknameCookie("unknown-batch-device"))
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("batch with an unknown device must fail, got %d %s", rec.Code, rec.Body.String())
	}
	snapshot := presenceManagerInstance.Snapshot(nil, "")
	for _, deviceID := range []string{"d-demo", "d-missing"} {
		if _, ok := snapshot[deviceID]; ok {
			t.Fatalf("a rejected batch must not acquire %s", deviceID)
		}
	}
}

// TestPresencePutWithTTL covers the ttl field of the presence API: a valid Go
// duration establishes a lease reported back as expires_at, invalid or
// non-positive values are rejected with 400, and omitting ttl keeps an active
// lease (browser sessions get no default lease).
func TestPresencePutWithTTL(t *testing.T) {
	useTempConfig(t)
	useSyntheticDevices(t)
	e := CreateEchoServerWithConfig(ServerConfig{DisableDeviceListing: true})
	const deviceID = "a-1-ttl"
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice(deviceID) })

	put := func(ua, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPut, "/api/v1/devices/"+deviceID+"/presence", strings.NewReader(body))
		req.RemoteAddr = "198.51.100.7:4321"
		req.Header.Set("User-Agent", ua)
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(nicknameCookie(ua))
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}

	before := time.Now()
	rec := put("browser-a", `{"mode":"control","ttl":"2h"}`)
	occ := decodeOccupancy(t, rec)
	if occ.State != OccupancyMine {
		t.Fatalf("expected control, got %s", occ.State)
	}
	if occ.ExpiresAt == nil {
		t.Fatalf("expected expires_at for a leased session")
	}
	leaseUntil := before.Add(2 * time.Hour)
	if occ.ExpiresAt.Before(leaseUntil.Add(-time.Second)) || occ.ExpiresAt.After(leaseUntil.Add(time.Second)) {
		t.Fatalf("expected expires_at at now+2h, got %v", occ.ExpiresAt)
	}

	// A plain heartbeat without ttl must keep the lease instead of dropping it.
	occ = decodeOccupancy(t, put("browser-a", `{"mode":"control"}`))
	if occ.ExpiresAt == nil || occ.ExpiresAt.Before(leaseUntil) {
		t.Fatalf("heartbeat must keep the lease deadline, got %v", occ.ExpiresAt)
	}

	// An empty ttl is also "keep the current lease".
	occ = decodeOccupancy(t, put("browser-a", `{"mode":"control","ttl":""}`))
	if occ.ExpiresAt == nil || occ.ExpiresAt.Before(leaseUntil) {
		t.Fatalf("empty ttl must keep the lease deadline, got %v", occ.ExpiresAt)
	}

	for _, body := range []string{
		`{"ttl":"soon"}`,                // not a duration
		`{"ttl":"-5m"}`,                 // non-positive
		`{"ttl":"25h"}`,                 // above the 24h cap
		`{"ttl":0}`,                     // not a string
		`{"ttl":"2h","mode":"observe"}`, // invalid mode still rejected
	} {
		if rec := put("browser-a", body); rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d %s", body, rec.Code, rec.Body.String())
		}
	}

	// Another caller's busy occupancy carries no expires_at: only the caller's
	// own session has one.
	blocked := put("browser-b", `{"mode":"control"}`)
	if blocked.Code != http.StatusLocked {
		t.Fatalf("expected 423 for the second caller, got %d %s", blocked.Code, blocked.Body.String())
	}
	var busyBody struct {
		Data Occupancy `json:"data"`
	}
	if err := json.Unmarshal(blocked.Body.Bytes(), &busyBody); err != nil {
		t.Fatalf("decode busy occupancy: %v", err)
	}
	if busyBody.Data.ExpiresAt != nil {
		t.Fatalf("busy occupancy must not carry expires_at, got %v", busyBody.Data.ExpiresAt)
	}
}

// TestPresencePutDefaultLeaseTTL pins the 12h default lease for an API token
// acquire that omits ttl (or sends an empty ttl), and checks that browser
// cookies, anonymous callers and read-only observers do not receive it: they
// stay on idle_timeout so page heartbeats cannot pin devices for 12h.
func TestPresencePutDefaultLeaseTTL(t *testing.T) {
	useTempConfig(t)
	useSyntheticDevices(t)
	e := CreateEchoServerWithConfig(ServerConfig{DisableDeviceListing: true})
	const deviceID = "a-1-default-ttl"
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice(deviceID) })
	token, err := createAPIToken("presence-default-ttl", TokenRoleUser)
	if err != nil {
		t.Fatalf("create api token: %v", err)
	}

	browserPut := func(body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPut, "/api/v1/devices/"+deviceID+"/presence", strings.NewReader(body))
		req.RemoteAddr = "198.51.100.7:4321"
		req.Header.Set("User-Agent", "browser-a")
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(nicknameCookie("browser-a"))
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}
	tokenPut := func(body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPut, "/api/v1/devices/"+deviceID+"/presence", strings.NewReader(body))
		req.RemoteAddr = "198.51.100.7:4321"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token.Token)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}
	assertExpiresNear := func(occ Occupancy, want time.Time, label string) {
		t.Helper()
		if occ.ExpiresAt == nil {
			t.Fatalf("%s: expected expires_at", label)
		}
		if occ.ExpiresAt.Before(want.Add(-time.Second)) || occ.ExpiresAt.After(want.Add(time.Second)) {
			t.Fatalf("%s: expected expires_at near %v, got %v", label, want, occ.ExpiresAt)
		}
	}

	for _, body := range []string{`{"mode":"control"}`, `{"mode":"control","ttl":""}`} {
		presenceManagerInstance.ReleaseDevice(deviceID)
		before := time.Now()
		occ := decodeOccupancy(t, tokenPut(body))
		assertExpiresNear(occ, before.Add(12*time.Hour), "API token "+body)
	}

	// A browser cookie / anonymous heartbeat gets no default lease.
	presenceManagerInstance.ReleaseDevice(deviceID)
	before := time.Now()
	occ := decodeOccupancy(t, browserPut(`{"mode":"control"}`))
	assertExpiresNear(occ, before.Add(defaultAccessConfig().Presence.IdleTimeout.Duration()), "browser control")
	// A second heartbeat still stays on the idle rule, not a 12h lease.
	before = time.Now()
	occ = decodeOccupancy(t, browserPut(`{"mode":"control"}`))
	assertExpiresNear(occ, before.Add(defaultAccessConfig().Presence.IdleTimeout.Duration()), "browser heartbeat")

	// An API token read-only observer also gets no default lease.
	presenceManagerInstance.ReleaseDevice(deviceID)
	before = time.Now()
	occ = decodeOccupancy(t, tokenPut(`{"mode":"readonly"}`))
	if occ.State != OccupancyReadOnly {
		t.Fatalf("expected readonly observer, got %s", occ.State)
	}
	assertExpiresNear(occ, before.Add(defaultAccessConfig().Presence.IdleTimeout.Duration()), "token readonly")
}

// TestPresenceBatchPutWithTTL applies the same ttl validation to the batch
// endpoint and reports the lease of every acquired device.
func TestPresenceBatchPutWithTTL(t *testing.T) {
	useTempConfig(t)
	useSyntheticDevices(t)
	e := CreateEchoServerWithConfig(ServerConfig{DisableDeviceListing: true})
	const deviceID = "a-1-batch-ttl"
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice(deviceID) })

	batch := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, "/api/v1/presence", strings.NewReader(body))
		req.RemoteAddr = "198.51.100.7:4321"
		req.Header.Set("User-Agent", "browser-a")
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(nicknameCookie("browser-a"))
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}

	rec := batch(`{"devices":{"` + deviceID + `":{"mode":"control","ttl":"90m"}}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Data struct {
			Devices map[string]Occupancy `json:"devices"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode batch response: %v", err)
	}
	occ := body.Data.Devices[deviceID]
	if occ.ExpiresAt == nil {
		t.Fatalf("expected expires_at in the batch response, got %s", rec.Body.String())
	}

	if rec := batch(`{"devices":{"` + deviceID + `":{"ttl":"2h0"}}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for an invalid batch ttl, got %d %s", rec.Code, rec.Body.String())
	}

	// A fresh API token batch acquire without ttl gets the default 12h lease;
	// a browser batch heartbeat stays on idle_timeout.
	const defaultID = "a-1-batch-default-ttl"
	const browserDefaultID = "a-1-batch-browser-default"
	t.Cleanup(func() {
		presenceManagerInstance.ReleaseDevice(defaultID)
		presenceManagerInstance.ReleaseDevice(browserDefaultID)
	})
	token, err := createAPIToken("batch-default-ttl", TokenRoleUser)
	if err != nil {
		t.Fatalf("create api token: %v", err)
	}
	tokenBatch := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, "/api/v1/presence", strings.NewReader(body))
		req.RemoteAddr = "198.51.100.7:4321"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token.Token)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}
	before := time.Now()
	rec = tokenBatch(`{"devices":{"` + defaultID + `":{"mode":"control"}}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for default batch ttl, got %d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode batch default response: %v", err)
	}
	occ = body.Data.Devices[defaultID]
	if occ.ExpiresAt == nil {
		t.Fatalf("expected expires_at for default batch lease, got %s", rec.Body.String())
	}
	wantDefault := before.Add(12 * time.Hour)
	if occ.ExpiresAt.Before(wantDefault.Add(-time.Second)) || occ.ExpiresAt.After(wantDefault.Add(time.Second)) {
		t.Fatalf("expected default 12h lease, got %v", occ.ExpiresAt)
	}

	before = time.Now()
	rec = batch(`{"devices":{"` + browserDefaultID + `":{"mode":"control"}}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for browser batch, got %d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode browser batch response: %v", err)
	}
	occ = body.Data.Devices[browserDefaultID]
	if occ.ExpiresAt == nil {
		t.Fatalf("expected expires_at for browser batch, got %s", rec.Body.String())
	}
	wantIdle := before.Add(defaultAccessConfig().Presence.IdleTimeout.Duration())
	if occ.ExpiresAt.Before(wantIdle.Add(-time.Second)) || occ.ExpiresAt.After(wantIdle.Add(time.Second)) {
		t.Fatalf("browser batch heartbeat must stay on idle timeout, got %v", occ.ExpiresAt)
	}
}

// TestPresenceBatchInvalidEntryHasNoSideEffects: the batch endpoint validates
// every entry before acquiring any, so one bad ttl must not leave the devices
// iterated before it acquired in random map order.
func TestPresenceBatchInvalidEntryHasNoSideEffects(t *testing.T) {
	useTempConfig(t)
	useSyntheticDevices(t)
	e := CreateEchoServerWithConfig(ServerConfig{DisableDeviceListing: true})
	const validID = "a-1-batch-side-effect"
	const invalidID = "a-2-batch-side-effect"
	t.Cleanup(func() {
		presenceManagerInstance.ReleaseDevice(validID)
		presenceManagerInstance.ReleaseDevice(invalidID)
	})

	body := `{"devices":{` +
		`"` + validID + `":{"mode":"control","ttl":"30m"},` +
		`"` + invalidID + `":{"mode":"control","ttl":"not-a-duration"}}}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/presence", strings.NewReader(body))
	req.RemoteAddr = "198.51.100.7:4321"
	req.Header.Set("User-Agent", "browser-a")
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(nicknameCookie("browser-a"))
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for the invalid entry, got %d %s", rec.Code, rec.Body.String())
	}

	// Neither device may have a session: validation must run before acquire.
	snap := httptest.NewRequest(http.MethodGet, "/api/v1/presence", nil)
	snap.RemoteAddr = "198.51.100.7:4321"
	snap.Header.Set("User-Agent", "browser-a")
	snapRec := httptest.NewRecorder()
	e.ServeHTTP(snapRec, snap)
	if snapRec.Code != http.StatusOK {
		t.Fatalf("snapshot failed: %d %s", snapRec.Code, snapRec.Body.String())
	}
	var snapBody struct {
		Data struct {
			Devices map[string]Occupancy `json:"devices"`
		} `json:"data"`
	}
	if err := json.Unmarshal(snapRec.Body.Bytes(), &snapBody); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	for _, deviceID := range []string{validID, invalidID} {
		if _, ok := snapBody.Data.Devices[deviceID]; ok {
			t.Fatalf("device %s was acquired despite the rejected batch", deviceID)
		}
	}
}

// decodeSnapshot extracts the occupancy of device a-1 from a snapshot response.
func decodeSnapshot(t *testing.T, rec *httptest.ResponseRecorder) Occupancy {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected status %d: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Data struct {
			Devices map[string]Occupancy `json:"devices"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	return body.Data.Devices["a-1"]
}

// TestPresenceReleaseKicksStreams makes sure an explicit release closes the
// session's websockets. Otherwise the released session keeps its screen and
// input stream while the device can already be acquired by someone else.
func TestPresenceReleaseKicksStreams(t *testing.T) {
	manager := newTestPresenceManager(t)
	alice := testIdentity("anon:alice", "sess-a")
	if _, err := manager.Acquire("a-1", alice, AccessModeControl, false, "ip", "ua"); err != nil {
		t.Fatalf("acquire failed: %v", err)
	}

	var reasons []string
	ref := &presenceSessionRef{DeviceID: "a-1", SessionID: alice.SessionID}
	unregister := manager.attachStream(ref, func(reason string) { reasons = append(reasons, reason) })
	if unregister == nil {
		t.Fatalf("expected a registered stream")
	}
	t.Cleanup(unregister)

	manager.Release("a-1", alice.SessionID)
	if len(reasons) != 1 {
		t.Fatalf("expected the release to close the stream, got %v", reasons)
	}
	if _, ok := manager.Mode("a-1", alice.SessionID); ok {
		t.Fatalf("session should be gone after release")
	}
}

// TestPresenceExpiresAtOmittedWhileStreaming: an open stream exempts the
// session from reaping regardless of any deadline, so reporting expires_at
// would make clients think a streaming session is about to expire.
func TestPresenceExpiresAtOmittedWhileStreaming(t *testing.T) {
	manager := newTestPresenceManager(t)
	alice := testIdentity("anon:alice", "sess-a")
	occ, err := manager.acquire("a-1", alice, AccessModeControl, false, "ip", "ua", time.Hour)
	if err != nil {
		t.Fatalf("acquire with ttl failed: %v", err)
	}
	if occ.ExpiresAt == nil {
		t.Fatalf("expected expires_at without a stream")
	}

	ref := &presenceSessionRef{DeviceID: "a-1", SessionID: alice.SessionID}
	unregister := manager.attachStream(ref, func(string) {})
	if unregister == nil {
		t.Fatalf("expected a registered stream")
	}
	if occ := manager.Occupancy("a-1", &alice.Identity, alice.SessionID); occ.ExpiresAt != nil {
		t.Fatalf("streaming session must not report expires_at, got %v", occ.ExpiresAt)
	}

	unregister()
	if occ := manager.Occupancy("a-1", &alice.Identity, alice.SessionID); occ.ExpiresAt == nil {
		t.Fatalf("expected expires_at again after the stream closed")
	}
}

// TestPresenceActiveStreamPreventsIdleRelease covers a screen stream that keeps
// rendering but sends no HTTP requests: it must not be reaped by idle_timeout.
func TestPresenceActiveStreamPreventsIdleRelease(t *testing.T) {
	manager := newTestPresenceManager(t)
	now := time.Now()
	manager.now = func() time.Time { return now }

	var released []string
	manager.onIdle = func(deviceID string) { released = append(released, deviceID) }

	cfg := defaultAccessConfig()
	cfg.Presence.IdleTimeout = IdleTimeout1m
	if _, err := setAccessConfig(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}

	alice := testIdentity("anon:alice", "sess-a")
	if _, err := manager.Acquire("a-1", alice, AccessModeControl, false, "ip", "ua"); err != nil {
		t.Fatalf("acquire failed: %v", err)
	}
	ref := &presenceSessionRef{DeviceID: "a-1", SessionID: alice.SessionID}
	unregister := manager.attachStream(ref, func(string) {})
	if unregister == nil {
		t.Fatalf("expected a registered stream")
	}

	manager.sweep(now.Add(5 * time.Minute))
	if len(released) != 0 {
		t.Fatalf("a streaming session must not be released: %v", released)
	}
	if _, ok := manager.Mode("a-1", alice.SessionID); !ok {
		t.Fatalf("streaming session disappeared")
	}

	unregister()
	manager.sweep(now.Add(2 * time.Minute))
	if len(released) != 1 || released[0] != "a-1" {
		t.Fatalf("expected the device release after the stream ended, got %v", released)
	}
}

// TestPresenceIdleReleaseSkipsReacquiredDevice reproduces the race between the
// sweeper's release decision and a new session: the release callback must not
// run once the device has been acquired again, or it closes the new session's
// adb connection.
func TestPresenceIdleReleaseSkipsReacquiredDevice(t *testing.T) {
	manager := newTestPresenceManager(t)
	now := time.Now()
	manager.now = func() time.Time { return now }

	var released []string
	manager.onIdle = func(deviceID string) { released = append(released, deviceID) }

	alice := testIdentity("anon:alice", "sess-a")
	if _, err := manager.Acquire("a-1", alice, AccessModeControl, false, "ip", "ua"); err != nil {
		t.Fatalf("acquire failed: %v", err)
	}
	manager.Release("a-1", alice.SessionID)

	bob := testIdentity("anon:bob", "sess-b")
	manager.beforeIdleRelease = func(deviceID string) {
		manager.beforeIdleRelease = nil
		if _, perr := manager.Acquire(deviceID, bob, AccessModeControl, false, "ip", "ua"); perr != nil {
			t.Fatalf("re-acquire failed: %v", perr)
		}
	}
	manager.sweep(now.Add(releaseGrace + time.Second))

	if len(released) != 0 {
		t.Fatalf("device was released despite a new session: %v", released)
	}
	if _, ok := manager.Mode("a-1", bob.SessionID); !ok {
		t.Fatalf("the new session must survive the stale release")
	}
}

// TestPresenceStreamReadOnlyForReadOnlySession checks the flag the device layer uses
// to drop input messages from a bidirectional streaming websocket.
func TestPresenceStreamReadOnlyForReadOnlySession(t *testing.T) {
	useTempConfig(t)
	const deviceID = "a-1-readonly"
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice(deviceID) })

	alice := testIdentity("anon:alice", "sess-a")
	bob := testIdentity("anon:bob", "sess-b")
	if _, err := presenceManagerInstance.Acquire(deviceID, alice, AccessModeControl, false, "ip", "ua"); err != nil {
		t.Fatalf("alice acquire failed: %v", err)
	}
	if _, err := presenceManagerInstance.Acquire(deviceID, bob, AccessModeReadOnly, false, "ip", "ua"); err != nil {
		t.Fatalf("bob acquire failed: %v", err)
	}

	readOnlyCtx := context.WithValue(context.Background(), presenceContextKey{}, &presenceSessionRef{DeviceID: deviceID, SessionID: bob.SessionID})
	controlCtx := context.WithValue(context.Background(), presenceContextKey{}, &presenceSessionRef{DeviceID: deviceID, SessionID: alice.SessionID})
	if !StreamReadOnly(readOnlyCtx) {
		t.Fatalf("read-only session stream should be read-only")
	}
	if StreamReadOnly(controlCtx) {
		t.Fatalf("control session stream must not be read-only")
	}
	if StreamReadOnly(context.Background()) {
		t.Fatalf("requests without a presence session are not read-only")
	}
}

func TestIsPassiveRequest(t *testing.T) {
	e := echo.New()
	cases := []struct {
		method string
		path   string
		route  string
		id     string
		want   bool
	}{
		{http.MethodGet, "/api/v1/devices/a-1", "/api/v1/devices/:device_id", "a-1", true},
		{http.MethodGet, "/api/v1/devices/m-host%3A5555", "/api/v1/devices/:device_id", "m-host%3A5555", true},
		{http.MethodGet, "/api/v1/devices/a-1/apps", "/api/v1/devices/:device_id/apps", "a-1", false},
		{http.MethodGet, "/api/v1/devices/a-1/uitree", "/api/v1/devices/:device_id/uitree", "a-1", false},
		{http.MethodPost, "/api/v1/devices/a-1", "/api/v1/devices/:device_id", "a-1", false},
		{http.MethodPut, "/api/v1/devices/a-1/meta", "/api/v1/devices/:device_id/meta", "a-1", true},
		{http.MethodGet, "/api/v1/devices/a-1/meta", "/api/v1/devices/:device_id/meta", "a-1", true},
		{http.MethodDelete, "/api/v1/devices/a-1/meta", "/api/v1/devices/:device_id/meta", "a-1", true},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		c := e.NewContext(req, httptest.NewRecorder())
		c.SetPath(tc.route)
		c.SetParamNames("device_id")
		c.SetParamValues(tc.id)
		if got := isPassiveRequest(c); got != tc.want {
			t.Errorf("%s %s: got %v want %v", tc.method, tc.path, got, tc.want)
		}
	}
}

func TestIsControlRequest(t *testing.T) {
	e := echo.New()
	cases := []struct {
		method string
		path   string
		want   bool
	}{
		{http.MethodGet, "/api/v1/devices/a-1", false},
		{http.MethodGet, "/api/v1/devices/a-1/uitree", false},
		{http.MethodGet, "/api/v1/devices/a-1/connect", true},
		{http.MethodDelete, "/api/v1/devices/a-1/connect", true},
		{http.MethodPost, "/api/v1/devices/a-1/actions/tap", true},
		{http.MethodPost, "/api/v1/devices/a-1/shell", true},
		{http.MethodPut, "/api/v1/devices/a-1/clipboard", true},
		{http.MethodPut, "/api/v1/devices/a-1/location", true},
		{http.MethodDelete, "/api/v1/devices/a-1/location", true},
		{http.MethodPost, "/api/v1/devices/a-1/apps/com.x/start", true},
		{http.MethodPost, "/api/v1/devices/a-1/apps/com.x/stop", true},
		{http.MethodDelete, "/api/v1/devices/a-1/apps/com.x", true},
		{http.MethodPost, "/api/v1/devices/a-1/apps", true},
		{http.MethodGet, "/api/v1/devices/a-1/apps", false},
		{http.MethodGet, "/api/v1/devices/a-1/files/sdcard", false},
		{http.MethodGet, "/api/v1/devices/a-1/files/sdcard/a.txt", false},
		{http.MethodPut, "/api/v1/devices/a-1/files/sdcard/a.txt", true},
		{http.MethodDelete, "/api/v1/devices/a-1/files/sdcard/a.txt", true},
		{http.MethodPut, "/api/v1/devices/a-1/directories/sdcard/dir", true},
		{http.MethodPut, "/api/v1/files/x", false},
		{http.MethodPut, "/api/v1/devices/a-1/meta", false},
		{http.MethodDelete, "/api/v1/devices/a-1/meta", false},
		{"ANY", "/proxy/devices/a-1/tcp:8100/status", true},
		{http.MethodGet, "/stream/devices/a-1/screen/scrcpy", false},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		c := e.NewContext(req, httptest.NewRecorder())
		if got := isControlRequest(c); got != tc.want {
			t.Errorf("%s %s: got %v want %v", tc.method, tc.path, got, tc.want)
		}
	}
}

// TestPresenceMiddlewareRejectsPlainClusterHeaders keeps a plain HTTP header
// from bypassing presence: only the authenticated cluster tunnel is trusted,
// because reverse proxies may forward client-supplied headers.
func TestPresenceMiddlewareRejectsPlainClusterHeaders(t *testing.T) {
	useTempConfig(t)
	useSyntheticDevices(t)
	const deviceID = "a-cluster-plain"
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice(deviceID) })

	owner := testIdentity("anon:owner", "sess-owner")
	if _, err := presenceManagerInstance.Acquire(deviceID, owner, AccessModeControl, false, "ip", "ua"); err != nil {
		t.Fatalf("acquire failed: %v", err)
	}

	e := echo.New()
	e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			identity := testIdentity("login:master", "sess-master")
			identity.Anonymous = false
			identity.Source = AuthSourceLogin
			c.Set(identityContextKey, &identity)
			return next(c)
		}
	})
	e.Use(presenceMiddleware(presenceManagerInstance))
	readOnlyStates := make(chan bool, 1)
	e.GET("/api/v1/devices/:device_id/connect", func(c echo.Context) error {
		readOnlyStates <- StreamReadOnly(c.Request().Context())
		return c.NoContent(http.StatusOK)
	})

	request := func() int {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/devices/"+deviceID+"/connect", nil)
		req.RemoteAddr = "127.0.0.1:41000"
		req.Header.Set(cluster.PresenceModeHeader, cluster.PresenceModeReadOnly)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec.Code
	}

	if code := request(); code != http.StatusLocked {
		t.Fatalf("a plain presence-mode header must not bypass presence, got %d", code)
	}
	select {
	case <-readOnlyStates:
		t.Fatalf("the rejected request must not reach the handler")
	default:
	}

	// Once the device is free the header must still be ignored: only a real
	// read-only session (or a tunnel request) marks the stream read-only.
	presenceManagerInstance.ReleaseDevice(deviceID)
	if code := request(); code != http.StatusOK {
		t.Fatalf("expected the free device to be acquired, got %d", code)
	}
	select {
	case readOnly := <-readOnlyStates:
		if readOnly {
			t.Fatalf("a plain presence-mode header must not mark the stream read-only")
		}
	case <-time.After(time.Second):
		t.Fatalf("the handler was not called")
	}
}

// TestPresenceMiddlewareTrustsTokenClusterPeerMode covers direct-mode slaves:
// a control-capable named API token plus the forwarded occupancy mode skips
// the slave's own presence check, while spoofing the header as an anonymous,
// login or persisted user-token caller does not.
func TestPresenceMiddlewareTrustsTokenClusterPeerMode(t *testing.T) {
	useTempConfig(t)
	useSyntheticDevices(t)
	token, err := createAPIToken("master-direct", TokenRoleUser)
	if err != nil {
		t.Fatalf("create token: %v", err)
	}
	observerToken, err := createAPIToken("observer-direct", TokenRoleObserver)
	if err != nil {
		t.Fatalf("create observer token: %v", err)
	}
	const deviceID = "a-direct-peer"
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice(deviceID) })

	owner := testIdentity("anon:owner", "sess-owner")
	if _, perr := presenceManagerInstance.Acquire(deviceID, owner, AccessModeControl, false, "ip", "ua"); perr != nil {
		t.Fatalf("acquire failed: %+v", perr)
	}

	// A persisted user token authenticates as its owner's identity with a user
	// role. The middleware marks it with UserToken, exactly like the real
	// apiTokenAuthMiddleware does for tokens issued through /api/v1/me.
	userToken := requestIdentity{
		Identity:  Identity{ID: "login:alice", Name: "alice", TokenRole: TokenRoleUser},
		SessionID: "sess-user-token",
		Source:    AuthSourceToken,
		UserToken: "ua-alice-user-token", // pragma: allowlist secret
	}

	e := echo.New()
	e.Use(apiTokenAuthMiddleware())
	e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if _, ok := identityFrom(c); !ok {
				switch c.Request().Header.Get("X-Test-Identity") {
				case "user-token":
					clone := userToken
					c.Set(identityContextKey, &clone)
					return next(c)
				case "login":
					identity := requestIdentity{
						Identity:  Identity{ID: "login:master", Name: "master"},
						SessionID: "sess-login",
						Source:    AuthSourceLogin,
					}
					c.Set(identityContextKey, &identity)
					return next(c)
				}
				identity := testIdentity("anon:spoof", "sess-spoof")
				c.Set(identityContextKey, &identity)
			}
			return next(c)
		}
	})
	e.Use(presenceMiddleware(presenceManagerInstance))
	readOnlyStates := make(chan bool, 1)
	handler := func(c echo.Context) error {
		readOnlyStates <- StreamReadOnly(c.Request().Context())
		return c.NoContent(http.StatusOK)
	}
	e.GET("/api/v1/devices/:device_id/connect", handler)
	e.GET("/stream/devices/:device_id/screen/frames", handler)

	requestPath := func(bearer, mode, fakeIdentity, path string) int {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.RemoteAddr = "127.0.0.1:41000"
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if mode != "" {
			req.Header.Set(cluster.PresenceModeHeader, mode)
		}
		if fakeIdentity != "" {
			req.Header.Set("X-Test-Identity", fakeIdentity)
		}
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec.Code
	}
	connectPath := "/api/v1/devices/" + deviceID + "/connect"
	streamPath := "/stream/devices/" + deviceID + "/screen/frames"
	request := func(bearer, mode, login string) int {
		return requestPath(bearer, mode, login, connectPath)
	}
	drainState := func() bool {
		t.Helper()
		select {
		case state := <-readOnlyStates:
			return state
		case <-time.After(time.Second):
			t.Fatal("handler was not called")
			return false
		}
	}

	// The API token alone must keep the slave's presence check.
	if code := request(token.Token, "", ""); code != http.StatusLocked {
		t.Fatalf("token without a presence mode must still be checked, got %d", code)
	}

	if code := request(token.Token, cluster.PresenceModeControl, ""); code != http.StatusOK {
		t.Fatalf("token peer with control mode must skip slave presence, got %d", code)
	}
	if readOnly := drainState(); readOnly {
		t.Fatal("a control peer stream must stay writable")
	}

	if code := requestPath(token.Token, cluster.PresenceModeReadOnly, "", streamPath); code != http.StatusOK {
		t.Fatalf("token peer with readonly mode must skip slave presence on a stream, got %d", code)
	}
	if readOnly := drainState(); !readOnly {
		t.Fatal("a readonly peer stream must stay read-only")
	}
	// A read-only forwarded mode must also block non-streaming control calls.
	if code := request(token.Token, cluster.PresenceModeReadOnly, ""); code != http.StatusForbidden {
		t.Fatalf("readonly peer must not control the device, got %d", code)
	}

	// Observer tokens never qualify as cluster peers: a forged control header
	// cannot bypass the observer role and take control of a busy device.
	if code := request(observerToken.Token, cluster.PresenceModeControl, ""); code != http.StatusForbidden {
		t.Fatalf("observer token with control header must stay read-only, got %d", code)
	}
	if code := requestPath(observerToken.Token, cluster.PresenceModeReadOnly, "", streamPath); code != http.StatusOK {
		t.Fatalf("observer token must still be able to observe, got %d", code)
	}
	if readOnly := drainState(); !readOnly {
		t.Fatal("observer token stream must stay read-only even with a forged mode header")
	}

	// Anonymous, login and persisted user-token callers cannot fabricate the
	// mode header: a user token is readable through /api/v1/me by its owner.
	for _, mode := range []string{cluster.PresenceModeControl, cluster.PresenceModeReadOnly} {
		if code := request("", mode, ""); code != http.StatusLocked {
			t.Fatalf("anonymous caller with %q header must be rejected, got %d", mode, code)
		}
		if code := request("", mode, "login"); code != http.StatusLocked {
			t.Fatalf("login caller with %q header must be rejected, got %d", mode, code)
		}
		if code := request("", mode, "user-token"); code != http.StatusLocked {
			t.Fatalf("user token with %q header must be rejected, got %d", mode, code)
		}
		if code := request(userToken.UserToken, mode, ""); code != http.StatusLocked {
			t.Fatalf("real user token bearer with %q header must be rejected, got %d", mode, code)
		}
	}
	select {
	case <-readOnlyStates:
		t.Fatal("rejected requests must not reach the handler")
	default:
	}
}

// TestStreamReadOnlyHonorsClusterFlag covers the flag the master forwards for
// remote observers, since the slave cannot resolve the master's session.
func TestStreamReadOnlyHonorsClusterFlag(t *testing.T) {
	if StreamReadOnly(context.Background()) {
		t.Fatalf("requests without a session are not read-only")
	}
	if !StreamReadOnly(cluster.WithPresenceReadOnly(context.Background(), true)) {
		t.Fatalf("the cluster read-only flag must mark the stream read-only")
	}
}

func TestPresenceReleaseOfflineDeviceUsesOwnerCallbacks(t *testing.T) {
	manager := newTestPresenceManager(t)
	alice := testIdentity("anon:alice", "sess-a")
	bob := testIdentity("anon:bob", "sess-b")
	if _, err := manager.Acquire("a-1", alice, AccessModeControl, false, "ip", "ua"); err != nil {
		t.Fatalf("alice acquire failed: %v", err)
	}
	if _, err := manager.Acquire("a-1", bob, AccessModeReadOnly, false, "ip", "ua"); err != nil {
		t.Fatalf("bob observe failed: %v", err)
	}
	if !manager.HasDeviceSessions("a-1") {
		t.Fatal("expected sessions before the offline release")
	}

	var idle []string
	var owners []string
	manager.onIdle = func(deviceID string) { idle = append(idle, deviceID) }
	manager.onOwnerIdle = func(deviceID, identityID string) {
		owners = append(owners, deviceID+"/"+identityID)
	}
	var reasons []string
	ref := &presenceSessionRef{DeviceID: "a-1", SessionID: alice.SessionID}
	unregister := manager.attachStream(ref, func(reason string) { reasons = append(reasons, reason) })
	if unregister == nil {
		t.Fatal("expected a registered stream")
	}
	t.Cleanup(unregister)

	manager.ReleaseOfflineDevice("a-1")
	if len(idle) != 0 {
		t.Fatalf("offline release must not call the whole-device idle callback: %v", idle)
	}
	if len(owners) != 2 {
		t.Fatalf("expected one owner callback per identity, got %v", owners)
	}
	if len(reasons) != 1 || reasons[0] != "device offline" {
		t.Fatalf("expected the offline release to close the stream, got %v", reasons)
	}
	if manager.HasDeviceSessions("a-1") {
		t.Fatal("sessions should be gone after the offline release")
	}
}
