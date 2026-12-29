package webserver

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/uiautodev/uiautodev/webserver/cluster"
)

// TestSetAccessConfigUpdatesRelayTrustedProxies verifies the server wiring that
// keeps the cluster relay's trusted proxy list in sync with access.auth: the
// list is installed at startup and a PUT /api/v1/settings/access refreshes it
// through the setAccessConfig hook without a restart.
func TestSetAccessConfigUpdatesRelayTrustedProxies(t *testing.T) {
	useTempConfig(t)
	t.Cleanup(func() { cluster.SetTrustedProxies(nil) })

	// Startup reads trusted_proxies from the persisted access config.
	initial := defaultAccessConfig()
	initial.Auth.TrustedProxies = []string{"10.0.0.0/8"}
	if _, err := setAccessConfig(initial); err != nil {
		t.Fatalf("save initial config: %v", err)
	}
	e := CreateEchoServerWithConfig(ServerConfig{DisablePluginAuth: true})

	if !cluster.TrustedProxyIP(net.ParseIP("10.0.0.9")) {
		t.Fatalf("configured CIDR must be trusted after server start")
	}
	if cluster.TrustedProxyIP(net.ParseIP("127.0.0.1")) {
		t.Fatalf("loopback must not be trusted when trusted_proxies omits it")
	}

	// Updating trusted_proxies through the HTTP API must refresh the relay
	// list via the hook installed by CreateEchoServerWithConfig.
	next := defaultAccessConfig()
	next.Auth.TrustedProxies = []string{"192.0.2.0/24"}
	body, err := json.Marshal(next)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	req := httptest.NewRequest(http.MethodPut, "/api/v1/settings/access", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT access config failed: %d %s", rec.Code, rec.Body.String())
	}

	if !cluster.TrustedProxyIP(net.ParseIP("192.0.2.7")) {
		t.Fatalf("new trusted CIDR must be installed without a restart")
	}
	if cluster.TrustedProxyIP(net.ParseIP("10.0.0.9")) {
		t.Fatalf("previous trusted CIDR must be dropped after the update")
	}
	if cluster.TrustedProxyIP(net.ParseIP("127.0.0.1")) {
		t.Fatalf("loopback must stay untrusted after the update")
	}
}

// TestCompileTrustedProxiesForClusterRelay checks the compiled networks that
// cross into the cluster package accept the exact hosts and reject others.
func TestCompileTrustedProxiesForClusterRelay(t *testing.T) {
	nets := compileTrustedProxies([]string{"127.0.0.1/32", "::1/128", "10.1.2.3"})
	matched := func(ip string) bool {
		parsed := net.ParseIP(ip)
		for _, network := range nets {
			if network.Contains(parsed) {
				return true
			}
		}
		return false
	}
	if !matched("127.0.0.1") || !matched("::1") || !matched("10.1.2.3") {
		t.Fatalf("trusted hosts must match: %v", nets)
	}
	if matched("10.1.2.4") {
		t.Fatalf("bare IP entry must behave as a single-host CIDR")
	}
}
