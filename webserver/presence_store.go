package webserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	// presenceStoreFileName holds the live device sessions next to config.json.
	presenceStoreFileName = "sessions.json"
	// presenceStoreVersion is bumped when the on-disk shape changes; unknown
	// versions are left untouched instead of half-restored.
	presenceStoreVersion = 1
	// presencePersistInterval bounds how often last-seen updates reach the
	// disk. Structural changes wake the writer immediately, so only heartbeats
	// trail the live state.
	presencePersistInterval = time.Second
	// presenceStoreMaxBytes rejects an implausibly large store instead of
	// loading it into memory.
	presenceStoreMaxBytes = 4 << 20
)

// persistedSession is the durable part of a device session. Streams, event
// subscribers, legacy aliases and tombstones describe connections and lookups
// that end with the process, so they stay in memory. TokenRole is deliberately
// omitted: Identity never serializes it, and a role changed while the process
// was down must not be restored.
type persistedSession struct {
	SessionID  string           `json:"session_id"`
	DeviceID   string           `json:"device_id"`
	Identity   Identity         `json:"identity"`
	Source     AuthSource       `json:"source"`
	Mode       DeviceAccessMode `json:"mode"`
	StartedAt  time.Time        `json:"started_at"`
	LastSeen   time.Time        `json:"last_seen"`
	Remote     string           `json:"remote,omitempty"`
	UA         string           `json:"ua,omitempty"`
	LeaseUntil time.Time        `json:"lease_until"`
}

// persistedPresence is the sessions.json document.
type persistedPresence struct {
	Version  int                `json:"version"`
	SavedAt  time.Time          `json:"saved_at"`
	Sessions []persistedSession `json:"sessions"`
}

// presenceStorePath returns where sessions persist: next to the config file
// the server writes, so -config-dir instances and tests stay isolated.
func presenceStorePath() string {
	configMu.Lock()
	path := writeConfigPathLocked()
	configMu.Unlock()
	return filepath.Join(filepath.Dir(path), presenceStoreFileName)
}

// EnablePresencePersistence turns on session persistence for the global
// manager. Entries are written next to the active config file and restored on
// the next start; call it once the config dir is final.
func EnablePresencePersistence() {
	presenceManagerInstance.EnablePersistence(presenceStorePath())
}

// FlushPresenceSessions writes the live sessions now. Long-running entries
// call it while shutting down so the last structural change is not lost.
func FlushPresenceSessions() {
	presenceManagerInstance.Flush()
}

// EnablePersistence restores the sessions written by an earlier process and
// keeps persisting them to path until Close. A second call only replaces the
// path: only one writer runs per manager.
func (m *PresenceManager) EnablePersistence(path string) {
	if path == "" {
		return
	}
	m.persistMu.Lock()
	m.persistPath = path
	if m.persistStarted {
		m.persistMu.Unlock()
		return
	}
	m.persistStarted = true
	m.persistMu.Unlock()
	removeStalePresenceTemps(path)
	m.restoreSessions(path)
	// A manager that was already closed gets a synchronous flush instead of a
	// goroutine that would exit before the wait group could track it.
	select {
	case <-m.stop:
		m.Flush()
		return
	default:
	}
	m.persistWG.Add(1)
	go m.persistLoop()
}

// storeState returns the configured path and whether writes are blocked
// because the file was written by a newer version.
func (m *PresenceManager) storeState() (string, bool) {
	m.persistMu.Lock()
	path := m.persistPath
	m.persistMu.Unlock()
	return path, m.persistBlocked.Load()
}

// Flush writes the live sessions to the store now. It is a no-op when
// persistence is disabled or the store belongs to a newer version.
func (m *PresenceManager) Flush() {
	path, blocked := m.storeState()
	if path == "" || blocked {
		return
	}
	// Read the access config before taking m.mu: loading config.json takes
	// configMu and file IO that must not run under the presence lock.
	enabled := getAccessConfig().Presence.Enabled

	// Serialize writes before taking the snapshot so concurrent flushes cannot
	// overwrite a newer snapshot with an older one.
	m.persistWriteMu.Lock()
	defer m.persistWriteMu.Unlock()
	m.persistDirty.Store(false)
	if !enabled {
		// Occupancy is off (desktop app or disabled setting): drop the file so
		// re-enabling presence does not restore sessions from an unused period.
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			m.persistDirty.Store(true)
			slog.Warn("presence: failed to remove sessions store", "path", path, "error", err)
		}
		return
	}
	m.mu.Lock()
	state := m.persistedStateLocked()
	m.mu.Unlock()
	if err := writePresenceState(path, state); err != nil {
		// Keep the dirty flag so the writer retries instead of silently
		// dropping the latest occupancy.
		m.persistDirty.Store(true)
		slog.Warn("presence: failed to persist sessions", "path", path, "error", err)
	}
}

// markPersist records that last-seen times moved. The writer loop flushes them
// within one interval.
func (m *PresenceManager) markPersist() {
	path, blocked := m.storeState()
	if path != "" && !blocked {
		m.persistDirty.Store(true)
	}
}

// markPersistNow persists a structural change (a session started, ended,
// changed mode or was preempted) before returning, so a crash right after the
// response cannot bring the session back. Heartbeats use markPersist and trail
// by at most one interval.
func (m *PresenceManager) markPersistNow() {
	path, blocked := m.storeState()
	if path == "" || blocked {
		return
	}
	m.Flush()
}

func (m *PresenceManager) persistLoop() {
	defer m.persistWG.Done()
	interval := m.persistEvery
	if interval <= 0 {
		interval = presencePersistInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-m.stop:
			m.Flush()
			return
		case <-ticker.C:
			if m.persistDirty.Swap(false) {
				m.Flush()
			}
		}
	}
}

// persistedStateLocked snapshots the sessions worth restoring. Caller must
// hold m.mu and have checked that presence is enabled.
func (m *PresenceManager) persistedStateLocked() persistedPresence {
	state := persistedPresence{Version: presenceStoreVersion, SavedAt: m.now().UTC()}
	for deviceID, device := range m.devices {
		for _, session := range device.sessions {
			state.Sessions = append(state.Sessions, persistedSession{
				SessionID:  session.SessionID,
				DeviceID:   deviceID,
				Identity:   session.Identity,
				Source:     session.Source,
				Mode:       session.Mode,
				StartedAt:  session.StartedAt,
				LastSeen:   session.LastSeen,
				Remote:     session.Remote,
				UA:         session.UA,
				LeaseUntil: session.LeaseUntil,
			})
		}
	}
	sort.Slice(state.Sessions, func(i, j int) bool {
		if state.Sessions[i].DeviceID != state.Sessions[j].DeviceID {
			return state.Sessions[i].DeviceID < state.Sessions[j].DeviceID
		}
		return state.Sessions[i].SessionID < state.Sessions[j].SessionID
	})
	return state
}

// restoreSessions loads the store into the manager. A missing or unreadable
// file only logs: a broken store must not keep the server from starting, and
// the next flush rewrites it.
func (m *PresenceManager) restoreSessions(path string) {
	state, err := readPresenceState(path)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		slog.Warn("presence: failed to read persisted sessions", "path", path, "error", err)
		return
	}
	if state.Version > presenceStoreVersion {
		// Left untouched: a newer build owns this file and a downgrade must not
		// overwrite it with an older shape.
		m.persistBlocked.Store(true)
		slog.Warn("presence: leaving sessions store written by a newer version", "path", path, "version", state.Version)
		return
	}
	if state.Version != presenceStoreVersion {
		slog.Warn("presence: ignoring persisted sessions with unknown version", "path", path, "version", state.Version)
		return
	}
	if !getAccessConfig().Presence.Enabled {
		// Occupancy is off (desktop app or disabled setting): drop any store
		// left by an earlier run so re-enabling presence does not restore
		// sessions from the disabled period.
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("presence: failed to remove sessions store", "path", path, "error", err)
		}
		return
	}
	now := m.now()
	// Newest first, so a duplicated identity keeps the session that was
	// actually in use when the old process stopped.
	sessions := make([]persistedSession, 0, len(state.Sessions))
	for _, persisted := range state.Sessions {
		role, valid := restoreIdentityRole(persisted)
		if !valid {
			continue
		}
		persisted.Identity.TokenRole = role
		// A role changed while the process was down must not be restored: an
		// observer keeps only a read-only session.
		if role == TokenRoleObserver && persisted.Mode == AccessModeControl {
			persisted.Mode = AccessModeReadOnly
		}
		// A clock that moved backwards must not create a session that never
		// goes idle.
		if persisted.LastSeen.After(now) {
			persisted.LastSeen = now
		}
		if persisted.LeaseUntil.After(now.Add(maxLeaseTTL)) {
			persisted.LeaseUntil = now.Add(maxLeaseTTL)
		}
		sessions = append(sessions, persisted)
	}
	sort.SliceStable(sessions, func(i, j int) bool {
		return sessions[i].LastSeen.After(sessions[j].LastSeen)
	})

	m.mu.Lock()
	defer m.mu.Unlock()
	restoredIDs := make(map[string]struct{}, len(sessions))
	for _, persisted := range sessions {
		if persisted.SessionID == "" || persisted.DeviceID == "" || !persisted.Mode.Valid() {
			continue
		}
		// One session ID resolves to one device: a hand-edited file must not
		// make locateSessionLocked pick a random device.
		if _, duplicate := restoredIDs[persisted.SessionID]; duplicate {
			continue
		}
		if m.sessionByIdentityLocked(persisted.DeviceID, persisted.Identity.ID) != nil {
			continue
		}
		device := m.devices[persisted.DeviceID]
		if device == nil {
			device = &devicePresence{sessions: make(map[string]*presenceSession)}
			m.devices[persisted.DeviceID] = device
		}
		if _, exists := device.sessions[persisted.SessionID]; exists {
			continue
		}
		restoredIDs[persisted.SessionID] = struct{}{}
		device.sessions[persisted.SessionID] = &presenceSession{
			SessionID:   persisted.SessionID,
			Identity:    persisted.Identity,
			Source:      persisted.Source,
			Mode:        persisted.Mode,
			StartedAt:   persisted.StartedAt,
			LastSeen:    persisted.LastSeen,
			Remote:      persisted.Remote,
			UA:          persisted.UA,
			LeaseUntil:  persisted.LeaseUntil,
			kicks:       make(map[int]func(string)),
			subscribers: make(map[int]func(SessionEvent)),
		}
	}
}

// restoreIdentityRole reports whether the identity of a persisted session is
// well formed and still exists, and returns its current role. API tokens and
// login users can be revoked, removed or changed to observer while the server
// is down. A config read error keeps the session with an empty role: a
// transient failure must not drop live occupancy.
func restoreIdentityRole(persisted persistedSession) (TokenRole, bool) {
	if persisted.Identity.ID == "" || !persisted.Source.Valid() {
		return "", false
	}
	switch persisted.Source {
	case AuthSourceToken:
		if tokenID, ok := strings.CutPrefix(persisted.Identity.ID, "token:"); ok {
			return apiTokenRole(tokenID)
		}
		// A user token acts as the user's own identity.
		return userRole(persisted.Identity.ID)
	case AuthSourceLogin:
		return userRole(persisted.Identity.ID)
	default:
		return "", true
	}
}

// apiTokenRole returns the current role of an API token. A config read error
// keeps the session with an empty role.
func apiTokenRole(id string) (TokenRole, bool) {
	tokens, err := getAPITokens()
	if err != nil {
		return "", true
	}
	for _, token := range tokens {
		if token.ID == id {
			return token.Role, true
		}
	}
	return "", false
}

// userRole returns the current role of a login user or user token owner. A
// user store read error keeps the session with an empty role.
func userRole(id string) (TokenRole, bool) {
	userMu.Lock()
	file, err := loadUserFileLocked()
	userMu.Unlock()
	if err != nil {
		return "", true
	}
	record, ok := file.Users[id]
	if !ok {
		return "", false
	}
	return record.Role, true
}

func readPresenceState(path string) (persistedPresence, error) {
	var state persistedPresence
	info, err := os.Stat(path)
	if err != nil {
		return state, err
	}
	if info.Size() > presenceStoreMaxBytes {
		return state, fmt.Errorf("store is larger than %d bytes", presenceStoreMaxBytes)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return state, err
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return state, err
	}
	return state, nil
}

// removeStalePresenceTemps drops temporary files a killed process left behind.
func removeStalePresenceTemps(path string) {
	matches, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".sessions-*.tmp"))
	if err != nil {
		return
	}
	for _, match := range matches {
		_ = os.Remove(match)
	}
}

// writePresenceState replaces the store atomically so a crash never leaves a
// half-written file. Session IDs and user names make the file private (0600).
func writePresenceState(path string, state persistedPresence) error {
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".sessions-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	// Flush the bytes before the rename: a rename that reaches the disk before
	// its data would leave an empty file behind after a power loss.
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	syncPresenceDir(dir)
	return nil
}

// syncPresenceDir makes the rename itself durable. Directories cannot be
// synced on Windows, where this is a no-op.
func syncPresenceDir(dir string) {
	handle, err := os.Open(dir)
	if err != nil {
		return
	}
	defer handle.Close()
	_ = handle.Sync()
}
