package cluster

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/hashicorp/yamux"
	"github.com/labstack/echo/v4"

	"github.com/uiautodev/uiautodev/webserver/device"
)

// MasterConfig configures the master side of the cluster.
type MasterConfig struct {
	Version string
	// NodeID is this node's stable cluster identity. It is reported to upstream
	// masters and used to detect aggregation cycles.
	NodeID string
	Relay  ADBRelayConfig
	// OnSlaveOffline is called after the last tunnel of a slave detaches or a
	// direct slave stops answering, with the global IDs of the devices in its
	// last snapshot. The master keeps that snapshot for the device list, so the
	// server needs this signal to release sessions that can no longer reach the
	// slave immediately instead of waiting for their idle timeout.
	OnSlaveOffline func(slaveID string, deviceIDs []string)
}

type slaveState struct {
	record      SlaveRecord
	hello       Hello
	sessions    map[string]*yamux.Session
	connectedAt time.Time
	lastSeen    time.Time

	// directOnline is maintained by the direct-mode poller. version is fetched
	// from the slave's /api/v1/server/config endpoint in direct mode.
	directOnline bool
	version      string
	nodeID       string
	directClient *http.Client
	// remoteIP is the peer address observed on the slave's tunnel connection
	// (or a direct slave URL host when it is an IP literal).
	remoteIP string

	snapshot   Snapshot
	snapshotAt time.Time
	refreshing bool
}

func (s *slaveState) online() bool {
	if s.record.IsDirect() {
		return s.directOnline
	}
	return len(s.sessions) > 0
}

func (s *slaveState) displayName() string {
	if s.record.Name != "" {
		return s.record.Name
	}
	return s.hello.Name
}

func (s *slaveState) session(kind string) *yamux.Session {
	session := s.sessions[kind]
	if session == nil && kind == SessionMedia {
		session = s.sessions[SessionControl]
	}
	return session
}

// Master aggregates slaves, proxies their API and records registrations.
type Master struct {
	store Store
	cfg   MasterConfig

	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.RWMutex
	slaves  map[string]*slaveState
	pollers map[string]*directPoller

	relays *relayManager
}

type directPoller struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func NewMaster(store Store, cfg MasterConfig) *Master {
	if cfg.Relay.Bind == "" && cfg.Relay.PortRange == [2]int{} && cfg.Relay.TTL == 0 {
		cfg.Relay = DefaultADBRelayConfig()
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &Master{
		store:   store,
		cfg:     cfg,
		ctx:     ctx,
		cancel:  cancel,
		slaves:  make(map[string]*slaveState),
		pollers: make(map[string]*directPoller),
	}
	m.relays = newRelayManager(m, cfg.Relay)
	m.loadRecords()
	return m
}

// NodeID returns this node's stable cluster identity.
func (m *Master) NodeID() string {
	return m.cfg.NodeID
}

// RefreshSnapshot re-fetches a slave's device inventory when it is online.
func (m *Master) RefreshSnapshot(slaveID string) {
	m.mu.RLock()
	state := m.slaves[slaveID]
	online := state != nil && state.online()
	m.mu.RUnlock()
	if online {
		go m.refreshSnapshot(slaveID)
	}
}

func (m *Master) loadRecords() {
	records, err := m.store.ListSlaves()
	if err != nil {
		slog.Warn("cluster: failed to load slave records", "error", err)
		return
	}
	for _, record := range records {
		m.reconcileRecord(record)
	}
}

func (m *Master) Close() {
	m.cancel()

	m.mu.Lock()
	pollers := make([]*directPoller, 0, len(m.pollers))
	for _, p := range m.pollers {
		pollers = append(pollers, p)
	}
	m.pollers = make(map[string]*directPoller)
	sessions := make([]*yamux.Session, 0)
	for _, state := range m.slaves {
		for _, session := range state.sessions {
			sessions = append(sessions, session)
		}
	}
	m.mu.Unlock()

	for _, p := range pollers {
		<-p.done
	}
	for _, session := range sessions {
		_ = session.Close()
	}
	m.relays.Close()
}

func (m *Master) ensureState(record SlaveRecord) *slaveState {
	m.mu.Lock()
	defer m.mu.Unlock()
	state := m.slaves[record.ID]
	if state == nil {
		state = &slaveState{sessions: make(map[string]*yamux.Session)}
		m.slaves[record.ID] = state
	}
	state.record = record
	if record.IsDirect() {
		if state.directClient != nil {
			state.directClient.CloseIdleConnections()
		}
		state.directClient = newDirectClient(record)
	} else {
		state.directClient = nil
	}
	return state
}

// reconcileRecord keeps the in-memory state and direct poller in sync with a
// persisted slave record.
func (m *Master) reconcileRecord(record SlaveRecord) {
	m.ensureState(record)
	if record.IsDirect() && !record.Disabled {
		m.startDirectPoller(record.ID)
		return
	}
	m.stopDirectPoller(record.ID)
}

func (m *Master) startDirectPoller(slaveID string) {
	m.stopDirectPoller(slaveID)

	m.mu.RLock()
	state := m.slaves[slaveID]
	ok := state != nil && state.record.IsDirect() && !state.record.Disabled
	m.mu.RUnlock()
	if !ok {
		return
	}

	ctx, cancel := context.WithCancel(m.ctx)
	poller := &directPoller{cancel: cancel, done: make(chan struct{})}
	m.mu.Lock()
	m.pollers[slaveID] = poller
	m.mu.Unlock()

	go func() {
		defer close(poller.done)
		m.runDirectPoller(ctx, slaveID)
	}()
}

func (m *Master) stopDirectPoller(slaveID string) {
	m.mu.Lock()
	poller := m.pollers[slaveID]
	delete(m.pollers, slaveID)
	m.mu.Unlock()
	if poller != nil {
		poller.cancel()
	}
}

func (m *Master) runDirectPoller(ctx context.Context, slaveID string) {
	m.refreshSnapshot(slaveID)
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.refreshSnapshot(slaveID)
		}
	}
}

func newDirectClient(record SlaveRecord) *http.Client {
	transport := &http.Transport{
		ResponseHeaderTimeout: slaveResponseHeaderTimeout,
		MaxIdleConns:          10,
		IdleConnTimeout:       90 * time.Second,
	}
	if record.Direct != nil && record.Direct.InsecureTLS {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec
	}
	return &http.Client{Transport: transport}
}

var upgrader = websocket.Upgrader{
	ReadBufferSize:  32 * 1024,
	WriteBufferSize: 32 * 1024,
	CheckOrigin:     func(*http.Request) bool { return true },
}

// Upgrades a slave's outbound WebSocket and starts its yamux session.
//
// Request: WebSocket upgrade with `Authorization: Bearer <slave-token>`
// Response: WebSocket carrying the yamux control and device streams
func (m *Master) ConnectHandler() echo.HandlerFunc {
	return func(c echo.Context) error {
		token := strings.TrimSpace(strings.TrimPrefix(c.Request().Header.Get(echo.HeaderAuthorization), "Bearer "))
		slaveID, secret, err := ParseToken(token)
		if err != nil {
			return writeAPI(c, http.StatusUnauthorized, 401, "invalid slave token", nil)
		}
		record, ok, err := m.store.GetSlave(slaveID)
		if err != nil {
			return writeAPI(c, http.StatusInternalServerError, 500, err.Error(), nil)
		}
		if !ok {
			return writeAPI(c, http.StatusUnauthorized, 401, "unknown slave", nil)
		}
		if record.IsDirect() {
			return writeAPI(c, http.StatusForbidden, 403, "slave is configured for direct mode", nil)
		}
		if record.Disabled {
			return writeAPI(c, http.StatusForbidden, 403, "slave is disabled", nil)
		}
		if subtle.ConstantTimeCompare([]byte(record.TokenHash), []byte(HashSecret(secret))) != 1 {
			return writeAPI(c, http.StatusUnauthorized, 401, "invalid slave token", nil)
		}

		conn, err := upgrader.Upgrade(c.Response(), c.Request(), nil)
		if err != nil {
			return nil
		}

		_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		var hello Hello
		if err := conn.ReadJSON(&hello); err != nil {
			slog.Warn("cluster: invalid slave hello", "slave", slaveID, "error", err)
			_ = conn.Close()
			return nil
		}
		_ = conn.SetReadDeadline(time.Time{})

		if hello.ProtocolVersion != ProtocolVersion {
			slog.Warn("cluster: incompatible slave protocol", "slave", slaveID, "got", hello.ProtocolVersion, "want", ProtocolVersion)
			_ = conn.Close()
			return nil
		}
		if hello.SlaveID != "" && hello.SlaveID != slaveID {
			slog.Warn("cluster: slave ID mismatch", "token_id", slaveID, "hello_id", hello.SlaveID)
			_ = conn.Close()
			return nil
		}
		kind := hello.Kind
		if kind != SessionControl && kind != SessionMedia {
			kind = SessionControl
		}
		hello.SlaveID = slaveID
		if hello.Name == "" {
			hello.Name = record.Name
		}

		session, err := yamux.Client(newWSConn(conn), yamuxConfig())
		if err != nil {
			slog.Warn("cluster: failed to start yamux", "slave", slaveID, "error", err)
			_ = conn.Close()
			return nil
		}

		m.attach(record, hello, kind, session, requestIPString(c))
		go func() {
			<-session.CloseChan()
			m.detach(record.ID, kind, session)
			_ = conn.Close()
		}()
		if kind == SessionControl || m.currentSession(record.ID, SessionControl) != nil {
			go m.refreshSnapshot(record.ID)
		}
		return nil
	}
}

func (m *Master) attach(record SlaveRecord, hello Hello, kind string, session *yamux.Session, remoteIP string) {
	// Read the store outside m.mu: the config-backed store may do disk I/O and
	// must not stall master read paths. A concurrently updated record is kept
	// current in memory by reconcileRecord, so only initialize a new state here.
	if latest, ok, err := m.store.GetSlave(record.ID); err == nil && ok {
		record = latest
	}
	m.mu.Lock()
	state := m.slaves[record.ID]
	if state == nil {
		state = &slaveState{sessions: make(map[string]*yamux.Session), record: record}
		m.slaves[record.ID] = state
	}
	old := state.sessions[kind]
	state.hello = hello
	if hello.NodeID != "" {
		state.nodeID = hello.NodeID
	}
	state.sessions[kind] = session
	if remoteIP != "" {
		state.remoteIP = remoteIP
	}
	now := time.Now()
	state.lastSeen = now
	if state.connectedAt.IsZero() {
		state.connectedAt = now
	}
	m.mu.Unlock()

	if old != nil && old != session {
		_ = old.Close()
	}
	slog.Info("cluster: slave session attached", "slave", record.ID, "kind", kind, "name", hello.Name)
}

func (m *Master) detach(slaveID, kind string, session *yamux.Session) {
	m.mu.Lock()
	state := m.slaves[slaveID]
	if state == nil {
		m.mu.Unlock()
		return
	}
	if state.sessions[kind] != session {
		m.mu.Unlock()
		return
	}
	delete(state.sessions, kind)
	state.lastSeen = time.Now()
	offline := len(state.sessions) == 0
	m.mu.Unlock()

	if offline {
		m.relays.CloseSlave(slaveID)
		m.notifySlaveOffline(slaveID)
	}
	slog.Info("cluster: slave session detached", "slave", slaveID, "kind", kind)
}

// notifySlaveOffline reports a slave that just became unreachable together with
// the devices cached in its last snapshot. It runs outside the master lock so
// the callback can release presence sessions and close their streams.
func (m *Master) notifySlaveOffline(slaveID string) {
	if m.cfg.OnSlaveOffline == nil {
		return
	}
	m.mu.RLock()
	state := m.slaves[slaveID]
	ids := make([]string, 0)
	if state != nil {
		ids = make([]string, 0, len(state.snapshot.Devices))
		for _, dev := range state.snapshot.Devices {
			ids = append(ids, GlobalDeviceID(slaveID, dev.ID))
		}
	}
	m.mu.RUnlock()
	m.cfg.OnSlaveOffline(slaveID, ids)
}

func (m *Master) currentSession(slaveID, kind string) *yamux.Session {
	m.mu.RLock()
	defer m.mu.RUnlock()
	state := m.slaves[slaveID]
	if state == nil {
		return nil
	}
	return state.session(kind)
}

// slaveResponseHeaderTimeout bounds waiting for a slave's response headers.
// App installs and uninstalls are exempt; see appInstallProxyTimeout and
// appUninstallProxyTimeout.
var slaveResponseHeaderTimeout = 30 * time.Second

// appInstallProxyTimeout replaces slaveResponseHeaderTimeout for a proxied app
// install. The slave answers only after it has received an upload or finished
// downloading the package from a URL; that download can take up to 30 minutes,
// so the default 30s would turn a successful remote install into a 502.
var appInstallProxyTimeout = 45 * time.Minute

// appUninstallProxyTimeout replaces slaveResponseHeaderTimeout for a proxied
// app uninstall. The device-side uninstall timeout is up to one minute, longer
// than the 30s default, so a slow device would otherwise make the master answer
// 502 while the slave is still uninstalling.
var appUninstallProxyTimeout = 2 * time.Minute

func (m *Master) transport(slaveID, kind string) *http.Transport {
	return m.transportWithTimeout(slaveID, kind, slaveResponseHeaderTimeout)
}

func (m *Master) transportWithTimeout(slaveID, kind string, headerTimeout time.Duration) *http.Transport {
	return &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			session := m.currentSession(slaveID, kind)
			if session == nil {
				return nil, fmt.Errorf("%w: %s", ErrSlaveOffline, slaveID)
			}
			return openHTTPStream(session)
		},
		DisableKeepAlives:     true,
		MaxIdleConns:          -1,
		IdleConnTimeout:       0,
		ResponseHeaderTimeout: headerTimeout,
	}
}

func (m *Master) newClient(slaveID, kind string) *http.Client {
	m.mu.RLock()
	state := m.slaves[slaveID]
	if state != nil && state.record.IsDirect() && state.directClient != nil {
		client := state.directClient
		m.mu.RUnlock()
		return client
	}
	m.mu.RUnlock()
	return &http.Client{Transport: m.transport(slaveID, kind)}
}

// isAppInstallRequest reports whether a device request uploads and installs a
// package, which only completes once the device finished installing it.
func isAppInstallRequest(method, path string) bool {
	return method == http.MethodPost && strings.HasSuffix(path, "/apps")
}

// isAppUninstallRequest reports whether a device request uninstalls an app,
// which can block on the device for up to 60s on iOS/vphone, 30s on
// Android/HarmonyOS or 15s on MYT.
func isAppUninstallRequest(method, path string) bool {
	if method != http.MethodDelete {
		return false
	}
	rest, ok := strings.CutPrefix(path, "/api/v1/devices/")
	if !ok {
		return false
	}
	deviceID, rest, ok := strings.Cut(rest, "/")
	if !ok || deviceID == "" {
		return false
	}
	appID, ok := strings.CutPrefix(rest, "apps/")
	return ok && appID != "" && !strings.Contains(appID, "/")
}

// appProxyTimeout returns the proxy header timeout override for long-running
// app requests, and whether an override applies.
func appProxyTimeout(method, path string) (time.Duration, bool) {
	switch {
	case isAppInstallRequest(method, path):
		return appInstallProxyTimeout, true
	case isAppUninstallRequest(method, path):
		return appUninstallProxyTimeout, true
	default:
		return 0, false
	}
}

// proxyTransport returns the transport for one proxied device request. App
// installs and uninstalls get a longer header timeout than the default.
func (m *Master) proxyTransport(slaveID, kind string, direct bool, method, path string) http.RoundTripper {
	timeout, longRunning := appProxyTimeout(method, path)
	if direct {
		client := m.newClient(slaveID, kind)
		switch {
		case client.Transport == nil && longRunning:
			return m.transportWithTimeout(slaveID, kind, timeout)
		case client.Transport == nil:
			return m.transport(slaveID, kind)
		case longRunning:
			return transportWithHeaderTimeout(client.Transport, timeout)
		default:
			return client.Transport
		}
	}
	if longRunning {
		return m.transportWithTimeout(slaveID, kind, timeout)
	}
	return m.transport(slaveID, kind)
}

// transportWithHeaderTimeout clones a transport with a different response
// header timeout, so the shared client's connection pool keeps its own default.
func transportWithHeaderTimeout(transport http.RoundTripper, timeout time.Duration) http.RoundTripper {
	base, ok := transport.(*http.Transport)
	if !ok {
		return transport
	}
	clone := base.Clone()
	clone.ResponseHeaderTimeout = timeout
	return clone
}

// slaveBaseURL returns the request base URL and direct connection config for
// a slave. Push slaves use the synthetic "http://slave" host carried over the
// yamux tunnel; direct slaves use the configured public origin.
func (m *Master) slaveBaseURL(slaveID string) (string, *DirectConfig) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	state := m.slaves[slaveID]
	if state == nil || !state.record.IsDirect() || state.record.Direct == nil {
		return "http://slave", nil
	}
	direct := *state.record.Direct
	return strings.TrimRight(direct.URL, "/"), &direct
}

// setDirectAuth applies the configured credential to an outbound request. The
// slave API token takes precedence over Basic Auth, which is kept for older
// slaves that do not issue API tokens.
func setDirectAuth(req *http.Request, direct *DirectConfig) {
	if direct == nil {
		return
	}
	if token := strings.TrimSpace(direct.Token); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
		return
	}
	if username := strings.TrimSpace(direct.Username); username != "" {
		req.SetBasicAuth(username, direct.Password)
	}
}

// presenceModeForContext returns the occupancy mode an upstream request acts
// with. Master-originated requests default to control because the master has
// already enforced its own users' presence rules.
func presenceModeForContext(ctx context.Context) string {
	if PresenceReadOnly(ctx) {
		return PresenceModeReadOnly
	}
	return PresenceModeControl
}

func (m *Master) newSlaveRequest(ctx context.Context, method, slaveID, path string, body io.Reader) (*http.Request, error) {
	base, direct := m.slaveBaseURL(slaveID)
	req, err := http.NewRequestWithContext(ctx, method, base+path, body)
	if err != nil {
		return nil, err
	}
	setDirectAuth(req, direct)
	if direct != nil && strings.TrimSpace(direct.Token) != "" {
		// Master-initiated device calls (/connect, MCP, clipboard, location...)
		// must also carry the peer mode, otherwise the slave treats them as an
		// ordinary shared-token caller and may reject them with 423/403.
		req.Header.Set(PresenceModeHeader, presenceModeForContext(ctx))
	}
	return req, nil
}

// PresenceModeHeader carries the caller's occupancy mode for requests the
// master forwards to a slave. Bidirectional streams must be enforced on the
// slave, which cannot resolve the master's presence session by itself.
const PresenceModeHeader = "X-Uiautodev-Presence-Mode"

// PresenceModeControl marks a forwarded request as coming from a controller.
const PresenceModeControl = "control"

// PresenceModeReadOnly is the header value for observer sessions.
const PresenceModeReadOnly = "readonly"

// ValidPresenceMode reports whether the header value is a forwarding mode the
// slave knows how to enforce.
func ValidPresenceMode(value string) bool {
	return value == PresenceModeControl || value == PresenceModeReadOnly
}

// ProxiedReadOnly reports whether a forwarded request belongs to an observer.
func ProxiedReadOnly(r *http.Request) bool {
	return r.Header.Get(PresenceModeHeader) == PresenceModeReadOnly
}

type presenceReadOnlyKey struct{}

// WithPresenceReadOnly marks the request as belonging to an observer session.
func WithPresenceReadOnly(ctx context.Context, readOnly bool) context.Context {
	return context.WithValue(ctx, presenceReadOnlyKey{}, readOnly)
}

// PresenceReadOnly reports whether the request belongs to an observer session.
func PresenceReadOnly(ctx context.Context) bool {
	readOnly, _ := ctx.Value(presenceReadOnlyKey{}).(bool)
	return readOnly
}

func (m *Master) slaveOnline(slaveID string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	state := m.slaves[slaveID]
	return state != nil && state.online()
}

type apiEnvelope struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

// slaveResponseError carries the HTTP status returned by a slave so callers can
// distinguish a missing device from an offline tunnel.
type slaveResponseError struct {
	Status  int
	Message string
	// Data is the slave's error payload, e.g. the occupancy of a busy device.
	Data json.RawMessage
}

func (e *slaveResponseError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("slave returned HTTP %d", e.Status)
}

func (m *Master) getJSON(ctx context.Context, slaveID, path string, out any) error {
	return m.doSlaveJSON(ctx, http.MethodGet, slaveID, path, nil, out)
}

func (m *Master) doSlaveJSON(ctx context.Context, method, slaveID, path string, body io.Reader, out any) error {
	req, err := m.newSlaveRequest(ctx, method, slaveID, path, body)
	if err != nil {
		return err
	}
	resp, err := m.newClient(slaveID, SessionControl).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var envelope apiEnvelope
	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		if resp.StatusCode/100 != 2 {
			return &slaveResponseError{Status: resp.StatusCode}
		}
		return err
	}
	if resp.StatusCode/100 != 2 {
		return &slaveResponseError{Status: resp.StatusCode, Message: envelope.Message, Data: envelope.Data}
	}
	if envelope.Code != 0 {
		status := envelope.Code
		if status < 400 || status > 599 {
			status = http.StatusBadGateway
		}
		return &slaveResponseError{Status: status, Message: envelope.Message, Data: envelope.Data}
	}
	if out != nil && len(envelope.Data) > 0 {
		return json.Unmarshal(envelope.Data, out)
	}
	return nil
}

func (m *Master) refreshSnapshot(slaveID string) {
	m.mu.Lock()
	state := m.slaves[slaveID]
	if state == nil || state.refreshing {
		m.mu.Unlock()
		return
	}
	state.refreshing = true
	direct := state.record.IsDirect()
	record := state.record
	m.mu.Unlock()

	ctx, cancel := context.WithTimeout(m.ctx, 15*time.Second)
	defer cancel()

	var snapshot Snapshot
	var version string
	var nodeID string
	var err error
	if direct {
		snapshot, version, nodeID, err = m.fetchDirectSnapshot(ctx, slaveID, record.IncludeNested)
	} else {
		path := "/api/v1/cluster/devices?" + m.snapshotQuery(record).Encode()
		err = m.getJSON(ctx, slaveID, path, &snapshot)
	}

	m.mu.Lock()
	state = m.slaves[slaveID]
	if state == nil {
		m.mu.Unlock()
		return
	}
	state.refreshing = false
	state.snapshotAt = time.Now()
	if err != nil {
		wasOnline := state.directOnline
		if direct {
			state.directOnline = false
		}
		m.mu.Unlock()
		slog.Warn("cluster: refresh devices failed", "slave", slaveID, "direct", direct, "error", err)
		if direct && wasOnline {
			m.relays.CloseSlave(slaveID)
			m.notifySlaveOffline(slaveID)
		}
		return
	}
	snapshot.UpdatedAt = time.Now()
	normalizeSnapshot(&snapshot)
	state.snapshot = snapshot
	state.lastSeen = time.Now()
	if direct {
		state.directOnline = true
		if version != "" {
			state.version = version
		}
		if nodeID != "" {
			state.nodeID = nodeID
		}
	}
	m.mu.Unlock()
}

// snapshotQuery builds the query for a slave's device inventory. The requester
// node id lets the slave drop devices that would loop back, and scope=all asks
// for devices the slave aggregated from its own slaves.
func (m *Master) snapshotQuery(record SlaveRecord) url.Values {
	query := url.Values{}
	if m.cfg.NodeID != "" {
		query.Set("visited", m.cfg.NodeID)
	}
	if record.IncludeNested {
		query.Set("scope", "all")
	}
	return query
}

// fetchDirectSnapshot aggregates devices from a direct slave. Slaves that
// report a node id are preferred via /api/v1/cluster/devices for full device
// props, falling back to the per-platform /api/v1/devices endpoint on failure.
func (m *Master) fetchDirectSnapshot(ctx context.Context, slaveID string, includeNested bool) (Snapshot, string, string, error) {
	var snapshot Snapshot
	var info struct {
		NodeID  string `json:"node_id"`
		Version string `json:"version"`
	}
	if err := m.getJSON(ctx, slaveID, "/api/v1/cluster/info", &info); err != nil {
		var respErr *slaveResponseError
		if errors.As(err, &respErr) && (respErr.Status == http.StatusUnauthorized || respErr.Status == http.StatusForbidden) {
			return snapshot, "", "", err
		}
		// Older slaves do not expose /api/v1/cluster/info (some serve the SPA
		// fallback page instead); read the version from the canonical server
		// config endpoint when available. Legacy slaves predating that route
		// leave the version empty.
		var cfg struct {
			Version string `json:"version"`
		}
		if err := m.getJSON(ctx, slaveID, "/api/v1/server/config", &cfg); err == nil {
			info.Version = cfg.Version
		}
	}

	// Without the slave's node identity a device chain cannot be built, so
	// nested aggregation would be unable to detect cycles. Treat older slaves
	// as leaf nodes instead.
	if includeNested && info.NodeID == "" {
		slog.Warn("cluster: slave does not report a node id, nested devices are skipped", "slave", slaveID)
		includeNested = false
	}

	ownChain := info.NodeID
	if ownChain == "" {
		// Fall back to the master-assigned id so cycles between this master and
		// a legacy direct slave still resolve (legacy slaves have no nested
		// devices, so the id only needs to be unique locally).
		ownChain = slaveID
	}

	visited := url.Values{}
	if m.cfg.NodeID != "" {
		visited.Set("visited", m.cfg.NodeID)
	}
	querySuffix := ""
	if encoded := visited.Encode(); encoded != "" {
		querySuffix = "&" + encoded
	}

	// Identity-aware slaves are masters too and report full device props (e.g.
	// vphone/simulator) from /api/v1/cluster/devices, while /api/v1/devices only
	// returns slim props. Prefer it whenever the slave reports a node id; only
	// nested requests ask for scope=all.
	if info.NodeID != "" {
		query := url.Values{}
		for key, values := range visited {
			query[key] = values
		}
		if includeNested {
			query.Set("scope", "all")
		}
		path := "/api/v1/cluster/devices"
		if encoded := query.Encode(); encoded != "" {
			path += "?" + encoded
		}
		var inventory Snapshot
		if err := m.getJSON(ctx, slaveID, path, &inventory); err == nil {
			appendDirectDevices(&snapshot, inventory.Devices, ownChain, includeNested)
			return snapshot, info.Version, info.NodeID, nil
		}
		// Fall back to the per-platform API below for nodes that do not support
		// the cluster inventory endpoint.
	}

	platforms := []string{"android", "ios", "harmony", "demo"}
	if info.NodeID == "" {
		// Slaves predating #209 only report MYT cloud phones for platform=myt.
		// Newer slaves reject it with 400, which the loop below skips.
		platforms = append(platforms, "myt")
	}
	for _, platform := range platforms {
		var devices []Device
		err := m.getJSON(ctx, slaveID, "/api/v1/devices?platform="+platform+querySuffix, &devices)
		if err != nil {
			var respErr *slaveResponseError
			if errors.As(err, &respErr) && respErr.Status != http.StatusUnauthorized && respErr.Status != http.StatusForbidden {
				// Unsupported platform or device listing disabled; skip it.
				continue
			}
			return snapshot, "", "", err
		}
		appendDirectDevices(&snapshot, devices, ownChain, includeNested)
	}
	return snapshot, info.Version, info.NodeID, nil
}

// appendDirectDevices copies devices reported by a direct slave into a snapshot,
// skipping nested ones (unless enabled) and filling in the node chain when the
// slave did not.
func appendDirectDevices(snapshot *Snapshot, devices []Device, ownChain string, includeNested bool) {
	seen := make(map[string]bool, len(snapshot.Devices)+len(devices))
	for _, dev := range snapshot.Devices {
		seen[dev.ID] = true
	}
	for _, dev := range devices {
		if dev.Remote && !includeNested {
			continue
		}
		// Slaves may report the same device from more than one platform query
		// (e.g. MYT cloud phones under android), so skip IDs already collected.
		if seen[dev.ID] {
			continue
		}
		seen[dev.ID] = true
		chain := dev.Chain
		if len(chain) == 0 {
			chain = []string{ownChain}
		}
		snapshot.Devices = append(snapshot.Devices, Device{
			ID:         dev.ID,
			Platform:   device.NormalizePlatform(dev.Platform),
			DeviceType: normalizeDeviceType(dev.Platform, dev.DeviceType, dev.ID, dev.Props),
			Props:      dev.Props,
			Disabled:   dev.Disabled,
			Chain:      chain,
		})
	}
}

// normalizeSnapshot fills in platform and device_type for snapshots from
// legacy slaves, including push-mode snapshots that bypass appendDirectDevices.
func normalizeSnapshot(snapshot *Snapshot) {
	for i := range snapshot.Devices {
		dev := &snapshot.Devices[i]
		kind := normalizeDeviceType(dev.Platform, dev.DeviceType, dev.ID, dev.Props)
		dev.Platform = device.NormalizePlatform(dev.Platform)
		dev.DeviceType = kind
	}
}

// normalizeDeviceType fills in the concrete device kind for peers that predate
// the device_type field, so legacy MYT devices still report platform android
// and device_type myt.
func normalizeDeviceType(platform string, kind device.DeviceKind, id string, props map[string]any) device.DeviceKind {
	if kind != "" {
		return kind
	}
	normalized := device.NormalizePlatform(platform)
	if normalized != platform {
		return device.DeviceKindMyT
	}
	return device.DeviceKindFromProps(normalized, id, props)
}

// RemoteDevices returns the aggregated devices of all online slaves.
func (m *Master) RemoteDevices(platform string) []Device {
	return m.RemoteDevicesFiltered(platform, nil)
}

// RemoteDevicesFiltered returns aggregated devices, skipping any device whose
// chain already contains a visited node id. Chains are extended with this
// node's identity so an upstream master can detect aggregation cycles.
func (m *Master) RemoteDevicesFiltered(platform string, visited map[string]bool) []Device {
	type refreshState struct {
		id         string
		online     bool
		snapshotAt time.Time
	}
	m.mu.RLock()
	states := make([]refreshState, 0, len(m.slaves))
	for _, state := range m.slaves {
		states = append(states, refreshState{
			id:         state.record.ID,
			online:     state.online(),
			snapshotAt: state.snapshotAt,
		})
	}
	m.mu.RUnlock()

	now := time.Now()
	for _, state := range states {
		if state.online && (state.snapshotAt.IsZero() || now.Sub(state.snapshotAt) > 5*time.Second) {
			go m.refreshSnapshot(state.id)
		}
	}

	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Device, 0)
	for _, state := range m.slaves {
		for _, dev := range state.snapshot.Devices {
			if platform != "" && dev.Platform != platform {
				continue
			}
			// The setting can be turned off while the slave is offline, so apply
			// it to cached entries instead of relying on the next refresh.
			if !state.record.IncludeNested && len(dev.Chain) > 1 {
				continue
			}
			// Drop devices that would loop back to this node, even if the slave
			// did not apply the visited filter itself.
			if chainIntersects(dev.Chain, visited) || chainContains(dev.Chain, m.cfg.NodeID) {
				continue
			}
			dev.ID = GlobalDeviceID(state.record.ID, dev.ID)
			dev.SlaveID = state.record.ID
			dev.SlaveName = state.displayName()
			dev.Remote = true
			dev.SlaveOnline = state.online()
			dev.Chain = appendChain(dev.Chain, m.cfg.NodeID)
			if !state.online() {
				dev.Disabled = true
			}
			out = append(out, dev)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// appendChain returns a copy of chain with nodeID appended. Empty nodeIDs are
// ignored so nodes without an identity can still aggregate (without cycle
// detection).
func appendChain(chain []string, nodeID string) []string {
	if nodeID == "" {
		return chain
	}
	out := make([]string, 0, len(chain)+1)
	out = append(out, chain...)
	out = append(out, nodeID)
	return out
}

// chainIntersects reports whether any node id in chain is in visited.
func chainIntersects(chain []string, visited map[string]bool) bool {
	if len(visited) == 0 {
		return false
	}
	for _, id := range chain {
		if visited[id] {
			return true
		}
	}
	return false
}

// chainContains reports whether chain includes nodeID.
func chainContains(chain []string, nodeID string) bool {
	if nodeID == "" {
		return false
	}
	for _, id := range chain {
		if id == nodeID {
			return true
		}
	}
	return false
}

// DeviceUnavailable reports whether a remote device is unusable because its
// slave is offline or disabled, or the device itself is disabled. It only reads
// the cached snapshot: unlike Device it never contacts the slave, so presence
// heartbeats stay cheap and a transient listing failure cannot release a live
// session. Unknown slaves are treated as unavailable because their devices can
// no longer be reached.
func (m *Master) DeviceUnavailable(globalID string) bool {
	slaveID, localID, ok := ParseGlobalDeviceID(globalID)
	if !ok {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	state := m.slaves[slaveID]
	if state == nil {
		return true
	}
	if state.record.Disabled || !state.online() {
		return true
	}
	for _, dev := range state.snapshot.Devices {
		if dev.ID == localID {
			return dev.Disabled
		}
	}
	return false
}

// Device returns a single cached remote device by global ID.
func (m *Master) Device(globalID string) (Device, bool) {
	slaveID, localID, ok := ParseGlobalDeviceID(globalID)
	if !ok {
		return Device{}, false
	}
	m.mu.RLock()
	state := m.slaves[slaveID]
	if state == nil {
		m.mu.RUnlock()
		return Device{}, false
	}
	online := state.online()
	record := state.record
	displayName := state.displayName()
	var found *Device
	for _, dev := range state.snapshot.Devices {
		if dev.ID == localID {
			copy := dev
			found = &copy
			break
		}
	}
	m.mu.RUnlock()

	if found != nil {
		dev := *found
		dev.ID = globalID
		dev.SlaveID = record.ID
		dev.SlaveName = displayName
		dev.Remote = true
		dev.SlaveOnline = online
		if !online {
			dev.Disabled = true
		}
		return dev, true
	}
	if !online {
		return Device{}, false
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var data device.DeviceInfo
	if err := m.getJSON(ctx, slaveID, "/api/v1/devices/"+localID, &data); err != nil {
		return Device{}, false
	}
	return Device{
		ID:          globalID,
		Platform:    device.NormalizePlatform(data.Platform),
		DeviceType:  normalizeDeviceType(data.Platform, data.DeviceType, localID, data.Props),
		Props:       data.Props,
		Disabled:    data.Disabled,
		SlaveID:     record.ID,
		SlaveName:   displayName,
		Remote:      true,
		SlaveOnline: true,
	}, true
}

// ResolveDevice implements the device resolver hook for MCP and other internal
// callers.
func (m *Master) ResolveDevice(globalID string) (device.Device, bool) {
	slaveID, localID, ok := ParseGlobalDeviceID(globalID)
	if !ok {
		return nil, false
	}
	m.mu.RLock()
	_, exists := m.slaves[slaveID]
	m.mu.RUnlock()
	if !exists {
		return nil, false
	}
	return newRemoteDevice(m, slaveID, localID, globalID), true
}

// RegisterRoutes mounts the master's cluster endpoints.
func (m *Master) RegisterRoutes(e *echo.Echo, managementAuth echo.MiddlewareFunc) {
	if managementAuth == nil {
		managementAuth = func(next echo.HandlerFunc) echo.HandlerFunc { return next }
	}
	e.GET(ConnectPath, m.ConnectHandler())
	e.GET("/api/v1/cluster/slaves", m.listSlavesHandler(), managementAuth)
	e.POST("/api/v1/cluster/slaves", m.createSlaveHandler(), managementAuth)
	e.PATCH("/api/v1/cluster/slaves/:slave_id", m.updateSlaveHandler(), managementAuth)
	e.DELETE("/api/v1/cluster/slaves/:slave_id", m.deleteSlaveHandler(), managementAuth)
	e.PUT(slaveTokenPath, m.rotateTokenHandler(), managementAuth)
	// Deprecated: use PUT .../token. Kept for backward compatibility.
	e.POST(legacySlaveRotateTokenPath, m.rotateTokenHandler(), managementAuth)
	e.POST("/api/v1/cluster/slaves/:slave_id/upgrade", m.upgradeSlaveHandler(), managementAuth)
}

// Lists registered cluster slaves with their online state.
//
// Request: none
// Response: APIResponse{data: []SlaveView}
func (m *Master) listSlavesHandler() echo.HandlerFunc {
	return func(c echo.Context) error {
		records, err := m.store.ListSlaves()
		if err != nil {
			return writeAPI(c, http.StatusInternalServerError, 500, err.Error(), nil)
		}
		views := make([]SlaveView, 0, len(records))
		for _, record := range records {
			views = append(views, m.view(record))
		}
		sort.Slice(views, func(i, j int) bool { return views[i].Name < views[j].Name })
		return writeAPI(c, http.StatusOK, 0, "ok", views)
	}
}

func slaveNameExists(records []SlaveRecord, name, excludeID string) bool {
	for _, record := range records {
		if record.ID == excludeID {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(record.Name), name) {
			return true
		}
	}
	return false
}

// Registers a push or direct cluster slave.
//
// Request: JSON {name, mode?: `push`|`direct`, direct?: {url, token?, username?, password?, insecure_tls?}, include_nested?}
// Response: APIResponse<{slave: SlaveView, token?: string = "slave-token"}>
func (m *Master) createSlaveHandler() echo.HandlerFunc {
	type request struct {
		Name          string        `json:"name" example:"Office Mac mini"`
		Mode          SlaveMode     `json:"mode,omitempty"`
		Direct        *DirectConfig `json:"direct"`
		IncludeNested *bool         `json:"include_nested"`
	}
	return func(c echo.Context) error {
		var req request
		if err := c.Bind(&req); err != nil {
			return writeAPI(c, http.StatusBadRequest, 400, "invalid request body", nil)
		}
		req.Name = strings.TrimSpace(req.Name)
		if req.Name == "" {
			return writeAPI(c, http.StatusBadRequest, 400, "name is required", nil)
		}

		direct := req.Mode == SlaveModeDirect || req.Direct != nil
		var directCfg *DirectConfig
		if direct {
			if req.Direct == nil {
				return writeAPI(c, http.StatusBadRequest, 400, "direct connection settings are required", nil)
			}
			url, err := NormalizeDirectURL(req.Direct.URL)
			if err != nil {
				return writeAPI(c, http.StatusBadRequest, 400, err.Error(), nil)
			}
			token := strings.TrimSpace(req.Direct.Token)
			username := strings.TrimSpace(req.Direct.Username)
			password := req.Direct.Password
			if username == "" {
				password = ""
			}
			if token == "" && (username == "" || password == "") {
				return writeAPI(c, http.StatusBadRequest, 400, "direct API token or Basic Auth username and password are required", nil)
			}
			directCfg = &DirectConfig{
				URL:         url,
				Token:       token,
				Username:    username,
				Password:    password, // pragma: allowlist secret
				InsecureTLS: req.Direct.InsecureTLS,
			}
		}

		records, err := m.store.ListSlaves()
		if err != nil {
			return writeAPI(c, http.StatusInternalServerError, 500, err.Error(), nil)
		}
		if slaveNameExists(records, req.Name, "") {
			return writeAPI(c, http.StatusConflict, 409, "name already exists", nil)
		}
		used := make(map[string]bool, len(records))
		for _, record := range records {
			used[record.ID] = true
		}
		var id string
		for {
			id, err = GenerateSlaveID()
			if err != nil {
				return writeAPI(c, http.StatusInternalServerError, 500, err.Error(), nil)
			}
			if !used[id] {
				break
			}
		}

		record := SlaveRecord{
			ID:            id,
			Name:          req.Name,
			IncludeNested: req.IncludeNested != nil && *req.IncludeNested,
			CreatedAt:     time.Now(),
		}
		if direct {
			record.Mode = SlaveModeDirect
			record.Direct = directCfg
			if err := m.store.SaveSlave(record); err != nil {
				return writeAPI(c, http.StatusInternalServerError, 500, err.Error(), nil)
			}
			m.reconcileRecord(record)
			return writeAPI(c, http.StatusOK, 0, "ok", map[string]any{
				"slave": m.view(record),
			})
		}

		secret, err := GenerateSecret()
		if err != nil {
			return writeAPI(c, http.StatusInternalServerError, 500, err.Error(), nil)
		}
		record.Mode = SlaveModePush
		record.TokenHash = HashSecret(secret)
		if err := m.store.SaveSlave(record); err != nil {
			return writeAPI(c, http.StatusInternalServerError, 500, err.Error(), nil)
		}
		m.reconcileRecord(record)
		return writeAPI(c, http.StatusOK, 0, "ok", map[string]any{
			"slave": m.view(record),
			"token": NewToken(id, secret),
		})
	}
}

// Updates a registered cluster slave.
//
// Request: JSON {name?, disabled?, direct?: {url?, token?, username?, password?, insecure_tls?}, include_nested?}
// Response: APIResponse{data: {slave: SlaveView}}
func (m *Master) updateSlaveHandler() echo.HandlerFunc {
	type directRequest struct {
		URL         *string `json:"url" example:"https://slave.example.com:8443"`
		Token       *string `json:"token" example:"ua-demo-token"`
		Username    *string `json:"username" example:"admin"`
		Password    *string `json:"password" example:"secret"`
		InsecureTLS *bool   `json:"insecure_tls"`
	}
	type request struct {
		Name          *string        `json:"name" example:"Office Mac mini"`
		Disabled      *bool          `json:"disabled"`
		Direct        *directRequest `json:"direct"`
		IncludeNested *bool          `json:"include_nested"`
	}
	return func(c echo.Context) error {
		id := c.Param("slave_id")
		record, ok, err := m.store.GetSlave(id)
		if err != nil {
			return writeAPI(c, http.StatusInternalServerError, 500, err.Error(), nil)
		}
		if !ok {
			return writeAPI(c, http.StatusNotFound, 404, "slave not found", nil)
		}
		var req request
		if err := c.Bind(&req); err != nil {
			return writeAPI(c, http.StatusBadRequest, 400, "invalid request body", nil)
		}
		if req.Name != nil {
			name := strings.TrimSpace(*req.Name)
			if name == "" {
				return writeAPI(c, http.StatusBadRequest, 400, "name is required", nil)
			}
			records, err := m.store.ListSlaves()
			if err != nil {
				return writeAPI(c, http.StatusInternalServerError, 500, err.Error(), nil)
			}
			if slaveNameExists(records, name, record.ID) {
				return writeAPI(c, http.StatusConflict, 409, "name already exists", nil)
			}
			record.Name = name
		}
		if req.Direct != nil {
			if !record.IsDirect() || record.Direct == nil {
				return writeAPI(c, http.StatusBadRequest, 400, "slave is not in direct mode", nil)
			}
			direct := *record.Direct
			if req.Direct.URL != nil {
				url, err := NormalizeDirectURL(*req.Direct.URL)
				if err != nil {
					return writeAPI(c, http.StatusBadRequest, 400, err.Error(), nil)
				}
				direct.URL = url
			}
			if req.Direct.Token != nil {
				// An omitted token keeps the stored one (the edit form never
				// receives the plaintext token); an explicit empty value
				// clears it so the node can switch to Basic Auth.
				direct.Token = strings.TrimSpace(*req.Direct.Token)
			}
			if req.Direct.Username != nil {
				direct.Username = strings.TrimSpace(*req.Direct.Username)
				if direct.Username == "" {
					direct.Password = ""
				}
			}
			if req.Direct.Password != nil && *req.Direct.Password != "" {
				direct.Password = *req.Direct.Password
			}
			if strings.TrimSpace(direct.Token) == "" &&
				(strings.TrimSpace(direct.Username) == "" || direct.Password == "") {
				return writeAPI(c, http.StatusBadRequest, 400, "direct API token or Basic Auth username and password are required", nil)
			}
			if req.Direct.InsecureTLS != nil {
				direct.InsecureTLS = *req.Direct.InsecureTLS
			}
			record.Direct = &direct
		}
		if req.Disabled != nil {
			record.Disabled = *req.Disabled
		}
		nestedChanged := false
		if req.IncludeNested != nil && record.IncludeNested != *req.IncludeNested {
			record.IncludeNested = *req.IncludeNested
			nestedChanged = true
		}
		if err := m.store.SaveSlave(record); err != nil {
			return writeAPI(c, http.StatusInternalServerError, 500, err.Error(), nil)
		}
		if record.Disabled {
			m.closeSlave(record.ID)
		} else {
			m.reconcileRecord(record)
			if nestedChanged {
				m.RefreshSnapshot(record.ID)
			}
		}
		return writeAPI(c, http.StatusOK, 0, "ok", m.view(record))
	}
}

// Deletes a registered cluster slave.
//
// Request: none
// Response: APIResponse{code, message}
func (m *Master) deleteSlaveHandler() echo.HandlerFunc {
	return func(c echo.Context) error {
		id := c.Param("slave_id")
		if _, ok, err := m.store.GetSlave(id); err != nil {
			return writeAPI(c, http.StatusInternalServerError, 500, err.Error(), nil)
		} else if !ok {
			return writeAPI(c, http.StatusNotFound, 404, "slave not found", nil)
		}
		m.closeSlave(id)
		if err := m.store.DeleteSlave(id); err != nil {
			return writeAPI(c, http.StatusInternalServerError, 500, err.Error(), nil)
		}
		return writeAPI(c, http.StatusOK, 0, "ok", nil)
	}
}

// Rotates a push slave token and returns the new secret once.
//
// Request: none
// Response: APIResponse<{slave: SlaveView, token: string = "slave-token"}>
func (m *Master) rotateTokenHandler() echo.HandlerFunc {
	return func(c echo.Context) error {
		id := c.Param("slave_id")
		record, ok, err := m.store.GetSlave(id)
		if err != nil {
			return writeAPI(c, http.StatusInternalServerError, 500, err.Error(), nil)
		}
		if !ok {
			return writeAPI(c, http.StatusNotFound, 404, "slave not found", nil)
		}
		if record.IsDirect() {
			return writeAPI(c, http.StatusBadRequest, 400, "direct slaves do not use tokens", nil)
		}
		secret, err := GenerateSecret()
		if err != nil {
			return writeAPI(c, http.StatusInternalServerError, 500, err.Error(), nil)
		}
		record.TokenHash = HashSecret(secret)
		if err := m.store.SaveSlave(record); err != nil {
			return writeAPI(c, http.StatusInternalServerError, 500, err.Error(), nil)
		}
		m.closeSlave(id)
		return writeAPI(c, http.StatusOK, 0, "ok", map[string]any{
			"slave": m.view(record),
			"token": NewToken(id, secret),
		})
	}
}

// Asks a running slave to quit so its supervisor can restart it with the
// latest release.
//
// Request: none
// Response: APIResponse<{status: string = "upgrading"}>
func (m *Master) upgradeSlaveHandler() echo.HandlerFunc {
	return func(c echo.Context) error {
		id := c.Param("slave_id")
		record, ok, err := m.store.GetSlave(id)
		if err != nil {
			return writeAPI(c, http.StatusInternalServerError, 500, err.Error(), nil)
		}
		if !ok {
			return writeAPI(c, http.StatusNotFound, 404, "slave not found", nil)
		}
		if record.Disabled {
			return writeAPI(c, http.StatusConflict, 409, ErrSlaveDisabled.Error(), nil)
		}
		if !m.slaveOnline(id) {
			return writeAPI(c, http.StatusConflict, 409, ErrSlaveOffline.Error(), nil)
		}
		ctx, cancel := context.WithTimeout(c.Request().Context(), 15*time.Second)
		defer cancel()
		if err := m.doSlaveJSON(ctx, http.MethodPost, id, "/api/v1/cluster/upgrade", nil, nil); err != nil {
			status := http.StatusBadGateway
			message := err.Error()
			var respErr *slaveResponseError
			if errors.As(err, &respErr) {
				switch {
				case respErr.Status == http.StatusUnauthorized:
					// A slave credential problem must not look like the
					// management session on the master expired.
					status = http.StatusBadGateway
				case respErr.Status == http.StatusNotFound || respErr.Status == http.StatusMethodNotAllowed || respErr.Status == http.StatusNotImplemented:
					// Old nodes without this route answer 404, or 405 from the
					// GET /* SPA fallback, or 501 from a bare mux.
					status = http.StatusConflict
					message = "slave does not support upgrade; upgrade it manually first"
				case respErr.Status >= 400 && respErr.Status <= 599:
					status = respErr.Status
				}
			} else if errors.Is(err, ErrSlaveOffline) {
				status = http.StatusConflict
			}
			return writeAPI(c, status, status, message, nil)
		}
		return writeAPI(c, http.StatusAccepted, 0, "upgrade requested", map[string]any{"status": "upgrading"})
	}
}

// directHostIP returns the IP literal host of a direct slave URL, or "" when
// the URL uses a hostname.
func directHostIP(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); ip != nil {
		return ip.String()
	}
	return ""
}

func (m *Master) view(record SlaveRecord) SlaveView {
	m.mu.RLock()
	defer m.mu.RUnlock()
	view := SlaveView{
		ID:            record.ID,
		Name:          record.Name,
		Mode:          record.DisplayMode(),
		Disabled:      record.Disabled,
		IncludeNested: record.IncludeNested,
		CreatedAt:     record.CreatedAt,
	}
	if record.Direct != nil {
		view.URL = record.Direct.URL
		view.IP = directHostIP(record.Direct.URL)
		view.Username = record.Direct.Username
		view.HasToken = strings.TrimSpace(record.Direct.Token) != ""
		view.InsecureTLS = record.Direct.InsecureTLS
	}
	state := m.slaves[record.ID]
	if state != nil {
		view.Name = state.displayName()
		view.Online = state.online()
		view.NodeID = state.nodeID
		view.LastSeen = state.lastSeen
		if state.remoteIP != "" {
			view.IP = state.remoteIP
		}
		for _, dev := range state.snapshot.Devices {
			// Cached nested devices must not be counted once the setting is off.
			if !record.IncludeNested && len(dev.Chain) > 1 {
				continue
			}
			view.DeviceCount++
		}
		if record.IsDirect() {
			view.Version = state.version
		} else {
			view.Version = state.hello.Version
		}
	}
	return view
}

func (m *Master) closeSlave(slaveID string) {
	m.stopDirectPoller(slaveID)
	m.mu.Lock()
	state := m.slaves[slaveID]
	delete(m.slaves, slaveID)
	var sessions []*yamux.Session
	if state != nil {
		for _, session := range state.sessions {
			sessions = append(sessions, session)
		}
	}
	m.mu.Unlock()
	for _, session := range sessions {
		_ = session.Close()
	}
	m.relays.CloseSlave(slaveID)
}

func writeAPI(c echo.Context, status, code int, message string, data any) error {
	body := map[string]any{
		"code":    code,
		"message": message,
	}
	if data != nil {
		body["data"] = data
	}
	return c.JSON(status, body)
}

// DeviceIDsByPlatform returns remote device IDs grouped by platform.
func (m *Master) DeviceIDsByPlatform(platforms []string) map[string][]string {
	out := make(map[string][]string, len(platforms))
	for _, platform := range platforms {
		out[platform] = []string{}
	}
	allowed := make(map[string]bool, len(platforms))
	for _, platform := range platforms {
		allowed[platform] = true
	}
	for _, dev := range m.RemoteDevices("") {
		if !allowed[dev.Platform] {
			continue
		}
		out[dev.Platform] = append(out[dev.Platform], dev.ID)
	}
	return out
}
