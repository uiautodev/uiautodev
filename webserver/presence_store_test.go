package webserver

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// tempPresenceStore returns a sessions.json path in a fresh directory.
func tempPresenceStore(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), presenceStoreFileName)
}

func newPersistedManager(t *testing.T, path string) *PresenceManager {
	t.Helper()
	manager := NewPresenceManager(nil)
	manager.persistEvery = 10 * time.Millisecond
	manager.EnablePersistence(path)
	t.Cleanup(manager.Close)
	return manager
}

func readStore(t *testing.T, path string) persistedPresence {
	t.Helper()
	state, err := readPresenceState(path)
	require.NoError(t, err)
	return state
}

func TestPresencePersistsSessionsAcrossRestart(t *testing.T) {
	useTempConfig(t)
	path := tempPresenceStore(t)

	first := newPersistedManager(t, path)
	owner := testIdentity("anon:owner", "sess-owner")
	occ, err := first.Acquire("a-1", owner, AccessModeControl, false, "127.0.0.1", "ua/1")
	require.Nil(t, err)
	sessionID := occ.SessionID
	require.NotEmpty(t, sessionID)

	// A second identity observing another device proves that more than one
	// device entry is restored.
	_, err = first.Acquire("a-2", testIdentity("anon:other", "sess-other"), AccessModeControl, false, "10.0.0.2", "ua/2")
	require.Nil(t, err)
	first.Close()

	state := readStore(t, path)
	require.Equal(t, presenceStoreVersion, state.Version)
	require.Len(t, state.Sessions, 2)

	second := newPersistedManager(t, path)
	restored, perr := second.Acquire("a-1", testIdentity("anon:owner", "sess-owner"), AccessModeControl, false, "127.0.0.1", "ua/1")
	require.Nil(t, perr)
	assert.Equal(t, sessionID, restored.SessionID, "the session id must survive the restart")
	assert.Equal(t, OccupancyMine, restored.State)
	assert.Equal(t, AccessModeControl, restored.Mode)

	// The restored session is still resolvable by its explicit id.
	mode, rerr := second.ResolveSession(sessionID, "a-1", owner.Identity.ID)
	require.Nil(t, rerr)
	assert.Equal(t, AccessModeControl, mode)

	// Another identity still sees the device as busy after the restart.
	busy, perr := second.Acquire("a-1", testIdentity("anon:other", "sess-other"), AccessModeControl, false, "10.0.0.2", "ua/2")
	require.NotNil(t, perr)
	assert.Equal(t, OccupancyBusy, busy.State)
}

func TestPresenceRestoresLeaseExpiry(t *testing.T) {
	useTempConfig(t)
	path := tempPresenceStore(t)

	saved := persistedPresence{
		Version: presenceStoreVersion,
		Sessions: []persistedSession{{
			SessionID:  "s-leased",
			DeviceID:   "a-1",
			Identity:   Identity{ID: "anon:owner", Name: "owner"},
			Source:     AuthSourceAnonymous,
			Mode:       AccessModeControl,
			StartedAt:  time.Now().Add(-time.Hour),
			LastSeen:   time.Now().Add(-time.Hour),
			LeaseUntil: time.Now().Add(time.Hour),
		}},
	}
	require.NoError(t, writePresenceState(path, saved))

	manager := newPersistedManager(t, path)
	// Idle far past the timeout, but the explicit lease keeps the session.
	manager.sweep(time.Now())
	mode, perr := manager.ResolveSession("s-leased", "a-1", "anon:owner")
	require.Nil(t, perr)
	assert.Equal(t, AccessModeControl, mode)
}

func TestPresenceDropsExpiredAndDuplicatedRestoredSessions(t *testing.T) {
	useTempConfig(t)
	path := tempPresenceStore(t)

	old := time.Now().Add(-48 * time.Hour)
	fresh := time.Now()
	saved := persistedPresence{
		Version: presenceStoreVersion,
		Sessions: []persistedSession{
			{
				SessionID: "s-expired", DeviceID: "a-1",
				Identity: Identity{ID: "anon:gone", Name: "gone"}, Source: AuthSourceAnonymous,
				Mode: AccessModeControl, StartedAt: old, LastSeen: old,
			},
			{
				SessionID: "s-older", DeviceID: "a-2",
				Identity: Identity{ID: "anon:dup", Name: "dup"}, Source: AuthSourceAnonymous,
				Mode: AccessModeControl, StartedAt: old, LastSeen: old,
			},
			{
				SessionID: "s-newer", DeviceID: "a-2",
				Identity: Identity{ID: "anon:dup", Name: "dup"}, Source: AuthSourceAnonymous,
				Mode: AccessModeReadOnly, StartedAt: fresh, LastSeen: fresh,
			},
			{
				SessionID: "", DeviceID: "a-3",
				Identity: Identity{ID: "anon:bad", Name: "bad"}, Source: AuthSourceAnonymous,
				Mode: AccessModeControl, StartedAt: fresh, LastSeen: fresh,
			},
		},
	}
	require.NoError(t, writePresenceState(path, saved))

	manager := newPersistedManager(t, path)
	manager.sweep(time.Now())

	mode, perr := manager.ResolveSession("s-newer", "a-2", "anon:dup")
	require.Nil(t, perr, "the newest session of a duplicated identity wins")
	assert.Equal(t, AccessModeReadOnly, mode)
	_, perr = manager.ResolveSession("s-older", "a-2", "anon:dup")
	require.NotNil(t, perr)
	_, perr = manager.ResolveSession("s-expired", "a-1", "anon:gone")
	require.NotNil(t, perr, "an idle session without a lease expires right after the restart")

	manager.Flush()
	state := readStore(t, path)
	require.Len(t, state.Sessions, 1)
	assert.Equal(t, "s-newer", state.Sessions[0].SessionID)
}

func TestPresencePersistenceSkipsDisabledPresence(t *testing.T) {
	useTempConfig(t)
	cfg := defaultAccessConfig()
	cfg.Presence.Enabled = false
	_, err := setAccessConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(ResetAccessConfigCache)

	path := tempPresenceStore(t)
	manager := newPersistedManager(t, path)
	_, perr := manager.Acquire("a-1", testIdentity("anon:owner", "sess-owner"), AccessModeControl, false, "127.0.0.1", "ua")
	require.Nil(t, perr)
	manager.Close()

	_, statErr := os.Stat(path)
	assert.ErrorIs(t, statErr, os.ErrNotExist, "the desktop keeps sessions in memory only")
}

func TestPresencePersistenceRemovesStoreWhenDisabled(t *testing.T) {
	useTempConfig(t)
	cfg := defaultAccessConfig()
	cfg.Presence.Enabled = false
	_, err := setAccessConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(ResetAccessConfigCache)

	path := tempPresenceStore(t)
	now := time.Now()
	require.NoError(t, writePresenceState(path, persistedPresence{
		Version: presenceStoreVersion,
		Sessions: []persistedSession{{
			SessionID: "s-left-over", DeviceID: "a-1",
			Identity: Identity{ID: "anon:old", Name: "old"}, Source: AuthSourceAnonymous,
			Mode: AccessModeControl, StartedAt: now, LastSeen: now,
		}},
	}))

	newPersistedManager(t, path)
	_, statErr := os.Stat(path)
	assert.ErrorIs(t, statErr, os.ErrNotExist, "a disabled startup must drop an old store")
}

func TestPresenceIgnoresBrokenOrUnknownStore(t *testing.T) {
	useTempConfig(t)
	path := tempPresenceStore(t)
	require.NoError(t, os.WriteFile(path, []byte("{not json"), 0o600))

	manager := newPersistedManager(t, path)
	occ, err := manager.Acquire("a-1", testIdentity("anon:owner", "sess-owner"), AccessModeControl, false, "127.0.0.1", "ua")
	require.Nil(t, err)
	assert.Equal(t, OccupancyMine, occ.State, "a broken store must not keep the server from starting")
	resolveMode, perr := manager.ResolveSession(occ.SessionID, "a-1", "anon:owner")
	require.Nil(t, perr)
	assert.Equal(t, AccessModeControl, resolveMode)

	// The next flush replaces the broken file with valid JSON.
	manager.Flush()
	state := readStore(t, path)
	assert.Equal(t, presenceStoreVersion, state.Version)
	require.Len(t, state.Sessions, 1)

	// A store written by a newer version is left untouched: a downgrade must
	// not overwrite it with an older shape.
	unknown := persistedPresence{Version: presenceStoreVersion + 1}
	data, marshalErr := json.Marshal(unknown)
	require.NoError(t, marshalErr)
	require.NoError(t, os.WriteFile(path, data, 0o600))

	fresh := newPersistedManager(t, path)
	_, perr = fresh.ResolveSession("s-anything", "a-1", "anon:owner")
	require.NotNil(t, perr)
	fresh.Flush()
	kept, readErr := readPresenceState(path)
	require.NoError(t, readErr)
	assert.Equal(t, presenceStoreVersion+1, kept.Version, "a newer store must survive a downgrade")
}

func TestPresenceStoreFileIsPrivate(t *testing.T) {
	useTempConfig(t)
	path := tempPresenceStore(t)
	manager := newPersistedManager(t, path)
	_, err := manager.Acquire("a-1", testIdentity("anon:owner", "sess-owner"), AccessModeControl, false, "127.0.0.1", "ua")
	require.Nil(t, err)
	manager.Flush()

	info, statErr := os.Stat(path)
	require.NoError(t, statErr)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

func TestPresencePersistenceWritesToConfigDir(t *testing.T) {
	configPath := useTempConfig(t)
	assert.Equal(t, filepath.Join(filepath.Dir(configPath), presenceStoreFileName), presenceStorePath())
}

func TestPresencePersistenceWritesOnStructuralChange(t *testing.T) {
	useTempConfig(t)
	path := tempPresenceStore(t)
	manager := NewPresenceManager(nil)
	// A long interval proves the immediate wake, not the periodic flush.
	manager.persistEvery = time.Hour
	manager.EnablePersistence(path)
	t.Cleanup(manager.Close)

	_, err := manager.Acquire("a-1", testIdentity("anon:owner", "sess-owner"), AccessModeControl, false, "127.0.0.1", "ua")
	require.Nil(t, err)
	require.Eventually(t, func() bool {
		state, readErr := readPresenceState(path)
		return readErr == nil && len(state.Sessions) == 1
	}, time.Second, 10*time.Millisecond)
}

func TestPresencePersistenceFlushesPeriodically(t *testing.T) {
	useTempConfig(t)
	path := tempPresenceStore(t)
	manager := newPersistedManager(t, path)
	occ, err := manager.Acquire("a-1", testIdentity("anon:owner", "sess-owner"), AccessModeControl, false, "127.0.0.1", "ua")
	require.Nil(t, err)
	manager.Flush()
	before := readStore(t, path).Sessions[0].LastSeen

	// Touch only marks the store dirty; the periodic flush must pick it up.
	manager.Touch("a-1", occ.SessionID)
	require.Eventually(t, func() bool {
		state, readErr := readPresenceState(path)
		return readErr == nil && len(state.Sessions) == 1 && state.Sessions[0].LastSeen.After(before)
	}, 3*time.Second, 10*time.Millisecond)
}

func TestPresenceReleaseIsPersistedImmediately(t *testing.T) {
	useTempConfig(t)
	path := tempPresenceStore(t)
	manager := NewPresenceManager(nil)
	// A long interval proves the structural change itself wrote the release.
	manager.persistEvery = time.Hour
	manager.EnablePersistence(path)
	t.Cleanup(manager.Close)

	occ, err := manager.Acquire("a-1", testIdentity("anon:owner", "sess-owner"), AccessModeControl, false, "127.0.0.1", "ua")
	require.Nil(t, err)
	require.Len(t, readStore(t, path).Sessions, 1)

	manager.Release("a-1", occ.SessionID)
	assert.Len(t, readStore(t, path).Sessions, 0, "the release must be on disk before Release returns")
}

func TestPresencePreemptionIsPersistedImmediately(t *testing.T) {
	useTempConfig(t)
	path := tempPresenceStore(t)
	manager := NewPresenceManager(nil)
	// A long interval proves the structural change itself wrote the takeover.
	manager.persistEvery = time.Hour
	manager.EnablePersistence(path)
	t.Cleanup(manager.Close)

	first, err := manager.Acquire("a-1", testIdentity("anon:owner", "sess-owner"), AccessModeControl, false, "127.0.0.1", "ua")
	require.Nil(t, err)
	require.Len(t, readStore(t, path).Sessions, 1)

	second, perr := manager.Acquire("a-1", testIdentity("anon:other", "sess-other"), AccessModeControl, true, "10.0.0.2", "ua")
	require.Nil(t, perr)
	assert.NotEqual(t, first.SessionID, second.SessionID)

	state := readStore(t, path)
	require.Len(t, state.Sessions, 1, "a preempted session must not stay in the store")
	assert.Equal(t, second.SessionID, state.Sessions[0].SessionID)
}

func TestPresenceDropsMalformedRestoredSessions(t *testing.T) {
	useTempConfig(t)
	path := tempPresenceStore(t)
	now := time.Now()
	saved := persistedPresence{
		Version: presenceStoreVersion,
		Sessions: []persistedSession{
			{
				SessionID: "s-no-identity", DeviceID: "a-1",
				Mode: AccessModeControl, StartedAt: now, LastSeen: now,
			},
			{
				SessionID: "s-bad-source", DeviceID: "a-1",
				Identity: Identity{ID: "anon:bad", Name: "bad"}, Source: "cookie",
				Mode: AccessModeControl, StartedAt: now, LastSeen: now,
			},
			{
				SessionID: "s-shared", DeviceID: "a-2",
				Identity: Identity{ID: "anon:one", Name: "one"}, Source: AuthSourceAnonymous,
				Mode: AccessModeControl, StartedAt: now, LastSeen: now.Add(-time.Minute),
			},
			{
				SessionID: "s-shared", DeviceID: "a-3",
				Identity: Identity{ID: "anon:two", Name: "two"}, Source: AuthSourceAnonymous,
				Mode: AccessModeControl, StartedAt: now, LastSeen: now,
			},
		},
	}
	require.NoError(t, writePresenceState(path, saved))

	manager := newPersistedManager(t, path)
	_, perr := manager.ResolveSession("s-no-identity", "a-1", "")
	require.NotNil(t, perr)
	_, perr = manager.ResolveSession("s-bad-source", "a-1", "anon:bad")
	require.NotNil(t, perr)

	// One session ID belongs to one device: the newest copy wins.
	mode, perr := manager.ResolveSession("s-shared", "a-3", "anon:two")
	require.Nil(t, perr)
	assert.Equal(t, AccessModeControl, mode)
	_, perr = manager.ResolveSession("s-shared", "a-2", "anon:one")
	require.NotNil(t, perr)
}

func TestPresenceDropsRestoredSessionOfDeletedToken(t *testing.T) {
	useTempConfig(t)
	path := tempPresenceStore(t)

	token, err := createAPIToken("ci", TokenRoleAdmin)
	require.NoError(t, err)
	identity := requestIdentity{
		Identity:  Identity{ID: "token:" + token.ID, Name: token.Name, TokenRole: token.Role},
		SessionID: "token-session",
		Source:    AuthSourceToken,
	}

	first := newPersistedManager(t, path)
	occ, perr := first.Acquire("a-1", identity, AccessModeControl, false, "127.0.0.1", "ua")
	require.Nil(t, perr)
	first.Close()
	require.Len(t, readStore(t, path).Sessions, 1)

	require.NoError(t, deleteAPIToken(token.ID))

	second := newPersistedManager(t, path)
	_, perr = second.ResolveSession(occ.SessionID, "a-1", "token:"+token.ID)
	require.NotNil(t, perr, "a session of a revoked token must not come back")
}

func TestPresenceRestoreDowngradesSessionsOfIdentitiesNowObserver(t *testing.T) {
	useTempConfig(t)
	path := tempPresenceStore(t)

	token, err := createAPIToken("ci", TokenRoleAdmin)
	require.NoError(t, err)
	user, err := ensureUserToken(Identity{ID: "login:alice", Name: "Alice"})
	require.NoError(t, err)

	tokenIdentity := requestIdentity{
		Identity:  Identity{ID: "token:" + token.ID, Name: token.Name, TokenRole: token.Role},
		SessionID: "token-session",
		Source:    AuthSourceToken,
	}
	loginIdentity := requestIdentity{
		Identity:  Identity{ID: user.ID, Name: user.Name, TokenRole: user.Role},
		SessionID: "login-session",
		Source:    AuthSourceLogin,
	}

	first := newPersistedManager(t, path)
	tokenOcc, perr := first.Acquire("a-1", tokenIdentity, AccessModeControl, false, "127.0.0.1", "ua")
	require.Nil(t, perr)
	loginOcc, perr := first.Acquire("a-2", loginIdentity, AccessModeControl, false, "127.0.0.1", "ua")
	require.Nil(t, perr)
	first.Close()

	_, err = updateAPITokenRole(token.ID, TokenRoleObserver)
	require.NoError(t, err)
	_, err = updateUserRole(user.ID, TokenRoleObserver)
	require.NoError(t, err)

	second := newPersistedManager(t, path)
	mode, perr := second.ResolveSession(tokenOcc.SessionID, "a-1", tokenIdentity.Identity.ID)
	require.Nil(t, perr)
	assert.Equal(t, AccessModeReadOnly, mode, "a token downgraded while down must restore read-only")

	mode, perr = second.ResolveSession(loginOcc.SessionID, "a-2", loginIdentity.Identity.ID)
	require.Nil(t, perr)
	assert.Equal(t, AccessModeReadOnly, mode, "a user downgraded while down must restore read-only")

	other := second.Occupancy("a-1", &Identity{ID: "anon:other"}, "")
	assert.Equal(t, OccupancyFree, other.State, "a downgraded observer must not keep the device controlled")
}

func TestPresenceDisablingConfigRemovesStore(t *testing.T) {
	useTempConfig(t)
	path := tempPresenceStore(t)
	manager := NewPresenceManager(nil)
	manager.persistEvery = 10 * time.Millisecond
	manager.EnablePersistence(path)
	t.Cleanup(manager.Close)

	occ, err := manager.Acquire("a-1", testIdentity("anon:owner", "sess-owner"), AccessModeControl, false, "127.0.0.1", "ua")
	require.Nil(t, err)
	require.NotEmpty(t, occ.SessionID)
	require.Len(t, readStore(t, path).Sessions, 1)

	previous := presenceManagerInstance
	presenceManagerInstance = manager
	t.Cleanup(func() { presenceManagerInstance = previous })

	cfg := getAccessConfig()
	cfg.Presence.Enabled = false
	_, configErr := setAccessConfig(cfg)
	require.NoError(t, configErr)

	_, statErr := os.Stat(path)
	assert.ErrorIs(t, statErr, os.ErrNotExist, "disabling presence must drop the persisted sessions")
}
