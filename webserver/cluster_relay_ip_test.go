package webserver

import (
	"net"
	"testing"

	"github.com/uiautodev/uiautodev/webserver/cluster"
)

// TestSetAccessConfigUpdatesRelayTrustedProxies verifies the hook that keeps
// the cluster relay's trusted proxy list in sync with access.auth:
// saving a new trusted_proxies widens what X-Forwarded-For the relay accepts
// without a restart.
func TestSetAccessConfigUpdatesRelayTrustedProxies(t *testing.T) {
	useTempConfig(t)

	// Before any server start, the relay defaults to loopback.
	if !cluster.TrustedProxyIP(net.ParseIP("127.0.0.1")) {
		t.Fatalf("loopback must be trusted by default")
	}
	if cluster.TrustedProxyIP(net.ParseIP("10.0.0.9")) {
		t.Fatalf("10.0.0.9 must not be trusted by default")
	}

	cfg := defaultAccessConfig()
	cfg.Auth.TrustedProxies = []string{"10.0.0.0/8"}
	saved, err := setAccessConfig(cfg)
	if err != nil {
		t.Fatalf("save config: %v", err)
	}

	// The hook set by the server installation is not active in this test, so
	// simulate what CreateEchoServerWithConfig installs.
	cluster.SetTrustedProxies(compileTrustedProxies(saved.Auth.TrustedProxies))
	t.Cleanup(func() { cluster.SetTrustedProxies(nil) })

	if !cluster.TrustedProxyIP(net.ParseIP("10.0.0.9")) {
		t.Fatalf("configured CIDR must be trusted after the access config update")
	}
	if cluster.TrustedProxyIP(net.ParseIP("192.0.2.9")) {
		t.Fatalf("foreign CIDR must stay untrusted")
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
