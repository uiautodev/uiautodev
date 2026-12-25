package webserver

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// useTempConfig points the config loader at a fresh file for the duration of a
// test and clears the access config cache afterwards.
func useTempConfig(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	SetConfigFile(path)
	ResetAccessConfigCache()
	t.Cleanup(func() {
		SetConfigFile("")
		ResetAccessConfigCache()
	})
	return path
}

func TestAccessConfigDefaults(t *testing.T) {
	useTempConfig(t)
	cfg := getAccessConfig()
	if !cfg.Presence.Enabled {
		t.Fatalf("expected presence enabled by default")
	}
	if cfg.Presence.Takeover != TakeoverAll {
		t.Fatalf("unexpected default takeover: %s", cfg.Presence.Takeover)
	}
	if cfg.Presence.IdleTimeout != IdleTimeout10m {
		t.Fatalf("unexpected default idle timeout: %s", cfg.Presence.IdleTimeout)
	}
	if !cfg.Presence.AllowObservers {
		t.Fatalf("expected observers allowed by default")
	}
	if len(cfg.Auth.TrustedProxies) != 2 || cfg.Auth.TrustedProxies[0] != "127.0.0.1/32" || cfg.Auth.TrustedProxies[1] != "::1/128" {
		t.Fatalf("expected loopback trusted proxies by default, got %v", cfg.Auth.TrustedProxies)
	}
	if cfg.Auth.SignoutURL != defaultSignoutURL {
		t.Fatalf("expected default signout url %q, got %q", defaultSignoutURL, cfg.Auth.SignoutURL)
	}
}

func TestAccessConfigEmptySignoutURLUsesDefault(t *testing.T) {
	path := useTempConfig(t)
	raw := `{"access":{"auth":{"signout_url":"  "}}}`
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	ResetAccessConfigCache()

	if got := getAccessConfig().Auth.SignoutURL; got != defaultSignoutURL {
		t.Fatalf("empty signout_url must use %q, got %q", defaultSignoutURL, got)
	}

	for _, raw := range []string{"", "  "} {
		t.Run("save "+raw, func(t *testing.T) {
			cfg := defaultAccessConfig()
			cfg.Auth.SignoutURL = raw
			saved, err := setAccessConfig(cfg)
			if err != nil {
				t.Fatalf("save config: %v", err)
			}
			if saved.Auth.SignoutURL != defaultSignoutURL {
				t.Fatalf("saved empty signout_url must use %q, got %q", defaultSignoutURL, saved.Auth.SignoutURL)
			}
		})
	}
}

func TestAccessConfigAuthWithoutTrustedProxiesKeepsDefault(t *testing.T) {
	path := useTempConfig(t)
	raw := `{"access":{"auth":{"require_identity":true}}}`
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	ResetAccessConfigCache()

	cfg := getAccessConfig()
	if len(cfg.Auth.TrustedProxies) != 2 || cfg.Auth.TrustedProxies[0] != "127.0.0.1/32" || cfg.Auth.TrustedProxies[1] != "::1/128" {
		t.Fatalf("expected default loopback trusted proxies, got %v", cfg.Auth.TrustedProxies)
	}
	if !cfg.Auth.RequireIdentity {
		t.Fatalf("require_identity not preserved")
	}
}

func TestAccessConfigExplicitEmptyTrustedProxiesIsKept(t *testing.T) {
	path := useTempConfig(t)
	raw := `{"access":{"auth":{"trusted_proxies":[]}}}`
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	ResetAccessConfigCache()

	cfg := getAccessConfig()
	if len(cfg.Auth.TrustedProxies) != 0 {
		t.Fatalf("explicit empty trusted_proxies must be preserved, got %v", cfg.Auth.TrustedProxies)
	}
}

func TestAccessConfigLegacyConflictPolicy(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want TakeoverPolicy
	}{
		{
			name: "legacy exclusive keeps admin takeover",
			raw:  `{"access":{"presence":{"conflict_policy":"exclusive"}}}`,
			want: TakeoverAdmin,
		},
		{
			name: "legacy preempt maps to all",
			raw:  `{"access":{"presence":{"conflict_policy":"preempt"}}}`,
			want: TakeoverAll,
		},
		{
			name: "new key wins over legacy key",
			raw:  `{"access":{"presence":{"takeover":"none","conflict_policy":"exclusive"}}}`,
			want: TakeoverNone,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := useTempConfig(t)
			if err := os.WriteFile(path, []byte(tc.raw), 0600); err != nil {
				t.Fatalf("write config: %v", err)
			}
			ResetAccessConfigCache()
			if got := getAccessConfig().Presence.Takeover; got != tc.want {
				t.Fatalf("legacy policy mapped to %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAccessConfigInvalidTakeoverFailsClosed(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{name: "typo", raw: `{"access":{"presence":{"takeover":"adminn"}}}`},
		{name: "empty", raw: `{"access":{"presence":{"takeover":""}}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := useTempConfig(t)
			if err := os.WriteFile(path, []byte(tc.raw), 0600); err != nil {
				t.Fatalf("write config: %v", err)
			}
			ResetAccessConfigCache()
			if got := getAccessConfig().Presence.Takeover; got != TakeoverNone {
				t.Fatalf("invalid takeover must fail closed to %q, got %q", TakeoverNone, got)
			}
		})
	}
}

func TestAccessConfigSaveRewritesLegacyConflictPolicy(t *testing.T) {
	path := useTempConfig(t)
	if err := os.WriteFile(path, []byte(`{"access":{"presence":{"conflict_policy":"exclusive"}}}`), 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	ResetAccessConfigCache()

	cfg := getAccessConfig()
	if cfg.Presence.Takeover != TakeoverAdmin {
		t.Fatalf("legacy policy not loaded: %q", cfg.Presence.Takeover)
	}
	if _, err := setAccessConfig(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("decode config: %v", err)
	}
	access, _ := raw["access"].(map[string]any)
	presence, _ := access["presence"].(map[string]any)
	if _, ok := presence["conflict_policy"]; ok {
		t.Fatalf("legacy conflict_policy should be removed on save: %s", data)
	}
	if presence["takeover"] != string(TakeoverAdmin) {
		t.Fatalf("takeover not written: %s", data)
	}
}

func TestAccessConfigValidation(t *testing.T) {
	cases := []struct {
		name string
		cfg  AccessConfig
	}{
		{name: "bad cidr", cfg: AccessConfig{Auth: AuthAccessConfig{TrustedProxies: []string{"not-an-ip"}}}},
		{name: "bad takeover", cfg: AccessConfig{Presence: PresenceAccessConfig{Takeover: "nope", IdleTimeout: IdleTimeout10m}}},
		{name: "bad idle", cfg: AccessConfig{Presence: PresenceAccessConfig{Takeover: TakeoverAll, IdleTimeout: "2m"}}},
		{name: "bad signout", cfg: AccessConfig{Auth: AuthAccessConfig{SignoutURL: "javascript:alert(1)"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateAccessConfig(tc.cfg); err == nil {
				t.Fatalf("expected validation error")
			}
		})
	}
}

func TestAccessConfigRoundTrip(t *testing.T) {
	path := useTempConfig(t)
	cfg := defaultAccessConfig()
	cfg.Auth.TrustedProxies = []string{"127.0.0.1/32", "10.0.0.1"}
	cfg.Auth.SignoutURL = "/oauth2/sign_out"
	cfg.Presence.Takeover = TakeoverNone
	cfg.Presence.IdleTimeout = IdleTimeout5m
	cfg.Presence.AllowObservers = false

	if _, err := setAccessConfig(cfg); err != nil {
		t.Fatalf("save failed: %v", err)
	}

	loaded := getAccessConfig()
	if loaded.Presence.Takeover != TakeoverNone {
		t.Fatalf("takeover not persisted: %s", loaded.Presence.Takeover)
	}
	if loaded.Presence.IdleTimeout != IdleTimeout5m {
		t.Fatalf("idle timeout not persisted: %s", loaded.Presence.IdleTimeout)
	}
	if loaded.Presence.AllowObservers {
		t.Fatalf("allow observers not persisted")
	}
	if len(loaded.Auth.TrustedProxies) != 2 {
		t.Fatalf("trusted proxies not persisted: %v", loaded.Auth.TrustedProxies)
	}

	// A fresh process must see the same values.
	ResetAccessConfigCache()
	reloaded := getAccessConfig()
	if reloaded.Presence.Takeover != TakeoverNone {
		t.Fatalf("takeover lost after cache reset: %s", reloaded.Presence.Takeover)
	}
	if _, err := parseCIDR("10.0.0.1"); err != nil {
		t.Fatalf("single IP should be accepted: %v", err)
	}
	if path == "" {
		t.Fatal("expected config path")
	}
}

func TestAccessConfigHTTP(t *testing.T) {
	useTempConfig(t)
	e := CreateEchoServerWithConfig(ServerConfig{DisablePluginAuth: true})

	get := httptest.NewRequest(http.MethodGet, "/api/v1/settings/access", nil)
	getRec := httptest.NewRecorder()
	e.ServeHTTP(getRec, get)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET failed: %d %s", getRec.Code, getRec.Body.String())
	}
	var loaded struct {
		Data struct {
			Config     AccessConfig `json:"config"`
			ConfigFile string       `json:"config_file"`
		} `json:"data"`
	}
	if err := json.Unmarshal(getRec.Body.Bytes(), &loaded); err != nil {
		t.Fatalf("decode config: %v", err)
	}
	if !loaded.Data.Config.Presence.Enabled {
		t.Fatalf("expected presence enabled in response")
	}
	if loaded.Data.ConfigFile == "" {
		t.Fatalf("expected config_file in response")
	}

	invalid := AccessConfig{Auth: AuthAccessConfig{TrustedProxies: []string{"nope"}}}
	body, _ := json.Marshal(invalid)
	put := httptest.NewRequest(http.MethodPut, "/api/v1/settings/access", bytes.NewReader(body))
	put.Header.Set("Content-Type", "application/json")
	putRec := httptest.NewRecorder()
	e.ServeHTTP(putRec, put)
	if putRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid CIDR, got %d %s", putRec.Code, putRec.Body.String())
	}

	valid := defaultAccessConfig()
	valid.Auth.TrustedProxies = []string{"127.0.0.1/32"}
	valid.Presence.Takeover = TakeoverAdmin
	valid.Presence.IdleTimeout = IdleTimeout30m
	body, _ = json.Marshal(valid)
	put = httptest.NewRequest(http.MethodPut, "/api/v1/settings/access", bytes.NewReader(body))
	put.Header.Set("Content-Type", "application/json")
	putRec = httptest.NewRecorder()
	e.ServeHTTP(putRec, put)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT failed: %d %s", putRec.Code, putRec.Body.String())
	}
	if got := getAccessConfig().Presence.IdleTimeout; got != IdleTimeout30m {
		t.Fatalf("config not applied immediately: %s", got)
	}
	if got := getAccessConfig().Presence.Takeover; got != TakeoverAdmin {
		t.Fatalf("policy not applied immediately: %s", got)
	}
}

func TestMeEndpoint(t *testing.T) {
	useTempConfig(t)
	e := CreateEchoServerWithConfig(ServerConfig{DisablePluginAuth: true})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	req.RemoteAddr = "198.51.100.9:1000"
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("me failed: %d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Data MeResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode me: %v", err)
	}
	if !body.Data.Anonymous || body.Data.AuthSource != AuthSourceAnonymous {
		t.Fatalf("expected anonymous identity: %+v", body.Data)
	}
	if !body.Data.PresenceEnabled {
		t.Fatalf("expected presence enabled")
	}
	if body.Data.SignoutURL != defaultSignoutURL {
		t.Fatalf("expected default signout_url %q, got %q", defaultSignoutURL, body.Data.SignoutURL)
	}
	if body.Data.ID == "" {
		t.Fatalf("expected identity id")
	}
}

// TestAccessConfigAuthOnlyKeepsPresenceDefaults covers the documented
// oauth2-proxy deployment: config.json only carries access.auth, so the
// presence section keeps its defaults instead of silently disabling occupancy.
func TestAccessConfigAuthOnlyKeepsPresenceDefaults(t *testing.T) {
	path := useTempConfig(t)
	raw := `{"access":{"auth":{"trusted_proxies":["127.0.0.1/32"]}}}`
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	ResetAccessConfigCache()

	cfg := getAccessConfig()
	if !cfg.Presence.Enabled {
		t.Fatalf("presence must stay enabled when only access.auth is configured")
	}
	if !cfg.Presence.AllowObservers {
		t.Fatalf("observers must stay allowed when only access.auth is configured")
	}
	if cfg.Presence.Takeover != TakeoverAll {
		t.Fatalf("unexpected takeover: %s", cfg.Presence.Takeover)
	}
	if cfg.Presence.IdleTimeout != IdleTimeout10m {
		t.Fatalf("unexpected idle timeout: %s", cfg.Presence.IdleTimeout)
	}
	if len(cfg.Auth.TrustedProxies) != 1 || cfg.Auth.TrustedProxies[0] != "127.0.0.1/32" {
		t.Fatalf("auth section lost: %+v", cfg.Auth)
	}
}

// TestAccessConfigExplicitFalseIsKept makes sure filling the defaults does not
// override values the user actually turned off.
func TestAccessConfigExplicitFalseIsKept(t *testing.T) {
	path := useTempConfig(t)
	raw := `{"access":{"presence":{"enabled":false,"allow_observers":false}}}`
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	ResetAccessConfigCache()

	cfg := getAccessConfig()
	if cfg.Presence.Enabled {
		t.Fatalf("presence.enabled=false was ignored")
	}
	if cfg.Presence.AllowObservers {
		t.Fatalf("presence.allow_observers=false was ignored")
	}
	if cfg.Presence.Takeover != TakeoverAll || cfg.Presence.IdleTimeout != IdleTimeout10m {
		t.Fatalf("unspecified presence keys should keep their defaults: %+v", cfg.Presence)
	}
}

func TestAccessConfigInvalidFileFallsBackToDefaults(t *testing.T) {
	useTempConfig(t)
	cfg := defaultAccessConfig()
	cfg.Presence.IdleTimeout = "bogus"
	// Bypass validation to simulate a hand-edited bad file.
	if err := mutateConfig(func(app *appConfig) {
		app.Access = &cfg
	}); err != nil {
		t.Fatalf("write failed: %v", err)
	}
	ResetAccessConfigCache()
	loaded := getAccessConfig()
	if loaded.Presence.IdleTimeout != IdleTimeout10m {
		t.Fatalf("expected defaults after invalid file, got %s", loaded.Presence.IdleTimeout)
	}
}
