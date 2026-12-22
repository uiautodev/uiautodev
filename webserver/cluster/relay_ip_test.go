package cluster

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// withTestTrustedProxies installs a trusted proxy list for the duration of the
// test and restores the loopback default afterwards.
func withTestTrustedProxies(t *testing.T, nets []*net.IPNet) {
	t.Helper()
	SetTrustedProxies(nets)
	t.Cleanup(func() { SetTrustedProxies(nil) })
}

func mustCIDR(t *testing.T, value string) *net.IPNet {
	t.Helper()
	_, network, err := net.ParseCIDR(value)
	require.NoError(t, err)
	return network
}

// requestIPFrom builds an echo context as if the request came from remoteAddr
// with the given forwarding headers and returns the IP recorded for the relay.
func requestIPFrom(remoteAddr string, headers map[string]string) net.IP {
	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/devices/r-s-d/connect", nil)
	req.RemoteAddr = remoteAddr
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	return requestIP(e.NewContext(req, httptest.NewRecorder()))
}

func TestRequestIPLoopbackFallback(t *testing.T) {
	assert.Equal(t, "127.0.0.1", requestIPFrom("127.0.0.1:5555", nil).String())
	assert.Equal(t, "::1", requestIPFrom("[::1]:5555", nil).String())
	assert.Equal(t, "10.1.2.3", requestIPFrom("10.1.2.3:5555", nil).String())
}

func TestRequestIPIgnoresForwardedHeadersFromUntrustedPeer(t *testing.T) {
	// The default trusted list is loopback only, so a public peer cannot forge
	// X-Forwarded-For to pin the lease to someone else's address.
	assert.Equal(t, "203.0.113.7", requestIPFrom("203.0.113.7:1000", map[string]string{
		"X-Forwarded-For": "198.51.100.9",
	}).String())

	// An unparseable forwarded value must fall back to the peer address too.
	assert.Equal(t, "127.0.0.1", requestIPFrom("127.0.0.1:1000", map[string]string{
		"X-Forwarded-For": "not-an-ip",
	}).String())
}

func TestRequestIPTrustsForwardedHeadersFromTrustedProxy(t *testing.T) {
	withTestTrustedProxies(t, []*net.IPNet{mustCIDR(t, "127.0.0.1/32"), mustCIDR(t, "::1/128")})

	// A reverse proxy on the same host forwards the real client address.
	assert.Equal(t, "198.51.100.9", requestIPFrom("127.0.0.1:1000", map[string]string{
		"X-Forwarded-For": "198.51.100.9",
	}).String())

	// Chained proxies: entries are walked from the right and trusted proxy hops
	// are skipped, so the lease binds to the client, not an intermediate proxy.
	assert.Equal(t, "198.51.100.9", requestIPFrom("127.0.0.1:1000", map[string]string{
		"X-Forwarded-For": "203.0.113.5, 198.51.100.9",
	}).String())

	// A client-supplied prefix is never trusted: with two trusted proxies the
	// chain looks like "spoofed, client, inner-proxy"; skipping trusted hops
	// from the right yields the real client address.
	withTestTrustedProxies(t, []*net.IPNet{
		mustCIDR(t, "127.0.0.1/32"),
		mustCIDR(t, "10.0.0.0/8"),
	})
	assert.Equal(t, "198.51.100.9", requestIPFrom("127.0.0.1:1000", map[string]string{
		"X-Forwarded-For": "203.0.113.5, 198.51.100.9, 10.0.0.2",
	}).String())

	// When every entry is a trusted proxy, the leftmost (furthest) wins.
	withTestTrustedProxies(t, []*net.IPNet{mustCIDR(t, "127.0.0.1/32"), mustCIDR(t, "::1/128")})
	assert.Equal(t, "127.0.0.1", requestIPFrom("127.0.0.1:1000", map[string]string{
		"X-Forwarded-For": "127.0.0.1, 127.0.0.1",
	}).String())

	// Bracketed IPv6 entries parse without the brackets.
	assert.Equal(t, "2001:db8::9", requestIPFrom("127.0.0.1:1000", map[string]string{
		"X-Forwarded-For": "[2001:db8::9]",
	}).String())

	// X-Real-IP is honored when X-Forwarded-For is absent.
	assert.Equal(t, "198.51.100.9", requestIPFrom("127.0.0.1:1000", map[string]string{
		"X-Real-IP": "198.51.100.9",
	}).String())

	// A malformed X-Forwarded-For entry from a trusted peer makes the chain
	// untrustworthy; the socket peer is the only identity left.
	assert.Equal(t, "127.0.0.1", requestIPFrom("127.0.0.1:1000", map[string]string{
		"X-Forwarded-For": "198.51.100.9, garbage",
	}).String())

	// IPv6 proxies are trusted on their own merits.
	assert.Equal(t, "198.51.100.9", requestIPFrom("[::1]:1000", map[string]string{
		"X-Forwarded-For": "198.51.100.9",
	}).String())
}

func TestRequestIPConfiguredCIDRTrustedProxy(t *testing.T) {
	withTestTrustedProxies(t, []*net.IPNet{mustCIDR(t, "10.0.0.0/8")})
	assert.Equal(t, "198.51.100.9", requestIPFrom("10.1.2.3:1000", map[string]string{
		"X-Forwarded-For": "198.51.100.9",
	}).String())
	assert.Equal(t, "10.1.2.3", requestIPFrom("10.1.2.3:1000", nil).String())
}

// TestSetTrustedProxiesNilRestoresLoopback verifies nil restores the loopback
// default while an explicit empty list trusts nobody.
func TestSetTrustedProxiesNilRestoresLoopback(t *testing.T) {
	withTestTrustedProxies(t, []*net.IPNet{mustCIDR(t, "10.0.0.0/8")})
	assert.True(t, trustedProxyIP(net.ParseIP("10.1.2.3")))

	// An explicitly empty list must trust nobody, mirroring an empty
	// trusted_proxies in config.json.
	SetTrustedProxies([]*net.IPNet{})
	assert.False(t, trustedProxyIP(net.ParseIP("10.1.2.3")))
	assert.False(t, trustedProxyIP(net.ParseIP("127.0.0.1")))

	// nil restores the loopback default.
	SetTrustedProxies(nil)
	assert.False(t, trustedProxyIP(net.ParseIP("10.1.2.3")))
	assert.True(t, trustedProxyIP(net.ParseIP("127.0.0.1")))
	assert.True(t, trustedProxyIP(net.ParseIP("::1")))
}

func TestLoopbackSameHost(t *testing.T) {
	assert.True(t, loopbackSameHost(net.ParseIP("::1"), net.ParseIP("127.0.0.1")))
	assert.True(t, loopbackSameHost(net.ParseIP("127.0.0.1"), net.ParseIP("::1")))
	assert.True(t, loopbackSameHost(net.ParseIP("::ffff:127.0.0.1"), net.ParseIP("127.0.0.1")))
	assert.True(t, loopbackSameHost(net.ParseIP("127.0.0.1"), net.ParseIP("127.0.0.1")))

	// Public addresses are never loopback, so the helper cannot equate them.
	assert.False(t, loopbackSameHost(net.ParseIP("203.0.113.7"), net.ParseIP("203.0.113.7")))
	assert.False(t, loopbackSameHost(net.ParseIP("::ffff:203.0.113.7"), net.ParseIP("203.0.113.7")))
	assert.False(t, loopbackSameHost(net.ParseIP("203.0.113.7"), net.ParseIP("::1")))
	assert.False(t, loopbackSameHost(nil, net.ParseIP("127.0.0.1")))
}

func TestRelayAllowsLoopbackFamilySwitch(t *testing.T) {
	sameIP := DefaultADBRelayConfig()
	sameIP.AllowSameIPOnly = true
	manager := newRelayManager(&Master{}, sameIP)
	defer manager.Close()

	// The /connect request arrived over IPv6 loopback while adb dials the relay
	// over IPv4 loopback; both must be accepted.
	r := &relay{manager: manager, allowedIP: net.ParseIP("::1")}
	assert.True(t, r.allowed(&net.TCPAddr{IP: net.ParseIP("127.0.0.1")}))
	assert.True(t, r.allowed(&net.TCPAddr{IP: net.ParseIP("::1")}))
	assert.True(t, r.allowed(&net.TCPAddr{IP: net.ParseIP("::ffff:127.0.0.1")}))

	// A lease recorded for a public IP rejects everything else, loopback
	// included: the family equivalence never widens a public lease.
	public := &relay{manager: manager, allowedIP: net.ParseIP("203.0.113.7")}
	assert.True(t, public.allowed(&net.TCPAddr{IP: net.ParseIP("203.0.113.7")}))
	assert.False(t, public.allowed(&net.TCPAddr{IP: net.ParseIP("203.0.113.8")}))
	assert.False(t, public.allowed(&net.TCPAddr{IP: net.ParseIP("127.0.0.1")}))
}

// startEchoAdbSlave starts an echo TCP server standing in for the slave's
// adbkit endpoint.
func startEchoAdbSlave(t *testing.T) (net.Listener, string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(conn)
		}
	}()
	return listener, listener.Addr().String()
}

// newRelayTestMaster builds a master with one direct-mode slave whose
// /connect endpoint reports the given adb endpoint address.
func newRelayTestMaster(t *testing.T, adbEndpoint string) *Master {
	t.Helper()
	const (
		slaveID = "relayip"
		localID = "a-relayip"
	)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/devices/"+localID+"/connect", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{
				"type":      "tcp",
				"transport": "adb",
				"endpoint":  adbEndpoint,
			},
		})
	})
	slave := httptest.NewServer(mux)
	t.Cleanup(slave.Close)

	record := SlaveRecord{ID: slaveID, Name: "relay-ip-slave", Mode: SlaveModeDirect, Direct: &DirectConfig{URL: slave.URL}}
	store := newMemoryStore()
	require.NoError(t, store.SaveSlave(SlaveRecord{
		ID:        slaveID,
		Name:      "relay-ip-slave",
		TokenHash: HashSecret("relay-ip-secret"), // pragma: allowlist secret
		CreatedAt: time.Now(),
	}))
	master := NewMaster(store, MasterConfig{
		Version: "test",
		Relay:   ADBRelayConfig{Bind: "127.0.0.1", PortRange: [2]int{0, 0}, AllowSameIPOnly: true},
	})
	t.Cleanup(master.Close)

	master.mu.Lock()
	master.slaves[slaveID] = &slaveState{
		record:       record,
		directOnline: true,
		directClient: newDirectClient(record),
	}
	master.mu.Unlock()
	return master
}

// createRelayLease walks the remote /connect route from remoteAddr and returns
// the created lease.
func createRelayLease(t *testing.T, master *Master, remoteAddr string, headers map[string]string) *relay {
	t.Helper()
	const (
		slaveID = "relayip"
		localID = "a-relayip"
	)
	deviceID := GlobalDeviceID(slaveID, localID)

	e := echo.New()
	master.RegisterRoutes(e, nil)
	e.GET("/api/v1/devices/:device_id/connect", func(c echo.Context) error {
		return c.NoContent(http.StatusNotImplemented)
	})
	e.DELETE("/api/v1/devices/:device_id/connect", func(c echo.Context) error {
		return c.NoContent(http.StatusOK)
	})
	e.Use(master.DeviceRouteMiddleware())

	req := httptest.NewRequest(http.MethodGet, "/api/v1/devices/"+deviceID+"/connect", nil)
	req.RemoteAddr = remoteAddr
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	master.relays.mu.Lock()
	defer master.relays.mu.Unlock()
	r := master.relays.relays[deviceID]
	require.NotNil(t, r, "relay lease must exist: %s", rec.Body.String())
	return r
}

// dialRelay sends payload through the relay listener and returns what the adb
// endpoint echoed back. The second return value reports whether the relay let
// the connection through at all.
func dialRelay(t *testing.T, r *relay, payload string) (string, bool) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", r.listener.Addr().String(), 5*time.Second)
	require.NoError(t, err)
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte(payload)); err != nil {
		return "", false
	}
	buf := make([]byte, len(payload))
	if _, err := io.ReadFull(conn, buf); err != nil {
		return "", false
	}
	return string(buf), true
}

// dialRelayExpectClosed verifies the relay closes a connection from a caller it
// must refuse: the echo never comes back.
func dialRelayExpectClosed(t *testing.T, r *relay, payload string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", r.listener.Addr().String(), 5*time.Second)
	require.NoError(t, err)
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	_, _ = conn.Write([]byte(payload))
	buf := make([]byte, len(payload))
	_, err = io.ReadFull(conn, buf)
	assert.Error(t, err, "the relay must not forward this connection to the adb endpoint")
}

// TestRemoteConnectLoopbackFamilySwitchIsAccepted covers the original issue:
// /connect over IPv6 loopback (localhost) while adb dials over IPv4 loopback.
func TestRemoteConnectLoopbackFamilySwitchIsAccepted(t *testing.T) {
	_, adbEndpoint := startEchoAdbSlave(t)
	master := newRelayTestMaster(t, adbEndpoint)

	r := createRelayLease(t, master, "[::1]:51001", nil)
	r.mu.Lock()
	assert.Equal(t, net.ParseIP("::1"), r.allowedIP)
	r.mu.Unlock()

	got, ok := dialRelay(t, r, "adb!")
	assert.True(t, ok, "IPv4 loopback adb must reach the lease recorded for ::1")
	assert.Equal(t, "adb!", got)
}

// TestRemoteConnectUsesTrustedForwardedIP walks the remote /connect route end
// to end: a request through a trusted loopback proxy with X-Forwarded-For must
// pin the relay lease to the forwarded client address, which the same-IP check
// then admits while other public addresses stay locked out.
func TestRemoteConnectUsesTrustedForwardedIP(t *testing.T) {
	withTestTrustedProxies(t, []*net.IPNet{mustCIDR(t, "127.0.0.1/32"), mustCIDR(t, "::1/128")})
	_, adbEndpoint := startEchoAdbSlave(t)
	master := newRelayTestMaster(t, adbEndpoint)

	r := createRelayLease(t, master, "127.0.0.1:51002", map[string]string{"X-Forwarded-For": "198.51.100.9"})
	r.mu.Lock()
	require.NotNil(t, r.allowedIP)
	assert.Equal(t, "198.51.100.9", r.allowedIP.String(), "lease must record the forwarded client IP")
	r.mu.Unlock()

	// The relay admits the forwarded client and refuses other public peers,
	// even though the HTTP request itself arrived from loopback.
	assert.True(t, r.allowed(&net.TCPAddr{IP: net.ParseIP("198.51.100.9")}))
	assert.False(t, r.allowed(&net.TCPAddr{IP: net.ParseIP("203.0.113.8")}))
	dialRelayExpectClosed(t, r, "nope")
}

// TestRemoteConnectRejectsForeignIP verifies the issue's constraint: a
// non-loopback peer that differs from the requester is still refused.
func TestRemoteConnectRejectsForeignIP(t *testing.T) {
	_, adbEndpoint := startEchoAdbSlave(t)
	master := newRelayTestMaster(t, adbEndpoint)

	r := createRelayLease(t, master, "203.0.113.7:51003", nil)
	r.mu.Lock()
	assert.Equal(t, "203.0.113.7", r.allowedIP.String())
	r.mu.Unlock()

	dialRelayExpectClosed(t, r, "adb?")
}
