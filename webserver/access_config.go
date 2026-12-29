package webserver

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/labstack/echo/v4"
)

// TakeoverPolicy controls who may take over a device that another identity
// already controls.
type TakeoverPolicy string

const (
	// TakeoverNone forbids takeover by every identity.
	TakeoverNone TakeoverPolicy = "none"
	// TakeoverAdmin allows only admin API tokens to take over a device.
	TakeoverAdmin TakeoverPolicy = "admin"
	// TakeoverAll allows every identity to take over a device.
	TakeoverAll TakeoverPolicy = "all"
)

// TakeoverPolicyList lists every supported takeover policy in UI order.
var TakeoverPolicyList = []TakeoverPolicy{TakeoverNone, TakeoverAdmin, TakeoverAll}

// Valid reports whether the policy is one of the supported values.
func (p TakeoverPolicy) Valid() bool {
	switch p {
	case TakeoverNone, TakeoverAdmin, TakeoverAll:
		return true
	default:
		return false
	}
}

// legacyTakeoverPolicies maps the two values the pre-rename conflict_policy
// field accepted onto the current takeover values. The mapping is not a pure
// rename:
//   - exclusive -> admin: the old token role let admin tokens preempt even
//     under exclusive, so admin keeps that exemption.
//   - preempt -> all: old preempt let browser, proxy and anonymous callers
//     preempt but never user tokens. all deliberately extends explicit
//     takeover to user tokens too; the three-tier model has no exact match.
var legacyTakeoverPolicies = map[string]TakeoverPolicy{
	"exclusive": TakeoverAdmin,
	"preempt":   TakeoverAll,
}

// normalizeTakeoverPolicy accepts both the current values and the legacy
// conflict_policy values. Unknown values are returned unchanged so validation
// can reject them instead of silently mapping them to a permissive policy.
func normalizeTakeoverPolicy(raw string) TakeoverPolicy {
	if policy, ok := legacyTakeoverPolicies[raw]; ok {
		return policy
	}
	return TakeoverPolicy(raw)
}

// DeviceAccessMode is the role a session holds on a device.
type DeviceAccessMode string

const (
	AccessModeControl  DeviceAccessMode = "control"
	AccessModeReadOnly DeviceAccessMode = "readonly"
)

// DeviceAccessModeList lists every supported access mode.
var DeviceAccessModeList = []DeviceAccessMode{AccessModeControl, AccessModeReadOnly}

// Valid reports whether the mode is one of the supported values.
func (m DeviceAccessMode) Valid() bool {
	switch m {
	case AccessModeControl, AccessModeReadOnly:
		return true
	default:
		return false
	}
}

// IdleTimeout is the configurable period after which an idle device session is
// released.
type IdleTimeout string

const (
	IdleTimeout1m  IdleTimeout = "1m"
	IdleTimeout5m  IdleTimeout = "5m"
	IdleTimeout10m IdleTimeout = "10m"
	IdleTimeout30m IdleTimeout = "30m"
	IdleTimeout1h  IdleTimeout = "1h"
)

// IdleTimeoutList lists every supported idle timeout.
var IdleTimeoutList = []IdleTimeout{IdleTimeout1m, IdleTimeout5m, IdleTimeout10m, IdleTimeout30m, IdleTimeout1h}

// Valid reports whether the timeout is one of the supported values.
func (t IdleTimeout) Valid() bool {
	switch t {
	case IdleTimeout1m, IdleTimeout5m, IdleTimeout10m, IdleTimeout30m, IdleTimeout1h:
		return true
	default:
		return false
	}
}

// Duration returns the timeout as a time.Duration. Unknown values fall back to
// the default (10 minutes).
func (t IdleTimeout) Duration() time.Duration {
	switch t {
	case IdleTimeout1m:
		return time.Minute
	case IdleTimeout5m:
		return 5 * time.Minute
	case IdleTimeout30m:
		return 30 * time.Minute
	case IdleTimeout1h:
		return time.Hour
	default:
		return 10 * time.Minute
	}
}

// AuthAccessConfig configures where identities come from.
type AuthAccessConfig struct {
	// TrustedProxies lists IPs or CIDRs whose X-Forwarded-* headers are trusted.
	TrustedProxies []string `json:"trusted_proxies" example:"[\"10.0.0.0/8\",\"192.168.0.0/16\"]"`
	// RequireIdentity rejects anonymous API requests when true.
	RequireIdentity bool `json:"require_identity"`
	// SignoutURL is the URL the sign-out action navigates to. Empty values use
	// defaultSignoutURL.
	SignoutURL string `json:"signout_url" example:"https://sso.example.com/logout"`
}

// PresenceAccessConfig configures device occupancy handling.
type PresenceAccessConfig struct {
	Enabled        bool           `json:"enabled"`
	Takeover       TakeoverPolicy `json:"takeover"`
	IdleTimeout    IdleTimeout    `json:"idle_timeout"`
	AllowObservers bool           `json:"allow_observers"`
}

// UnmarshalJSON treats absent keys as "use the default" instead of as the bool
// zero value. Both Enabled and AllowObservers default to true, so a config.json
// that only sets access.auth (the oauth2-proxy example in the docs) must not
// silently disable presence. Values that are present, including explicit
// false, are kept.
//
// The legacy conflict_policy key is still read and mapped onto takeover (see
// legacyTakeoverPolicies for the semantic differences), so an existing
// config.json keeps working until the next save rewrites it.
func (p *PresenceAccessConfig) UnmarshalJSON(data []byte) error {
	type shadow struct {
		Enabled              *bool        `json:"enabled"`
		Takeover             *string      `json:"takeover"`
		LegacyConflictPolicy *string      `json:"conflict_policy"`
		IdleTimeout          *IdleTimeout `json:"idle_timeout"`
		AllowObservers       *bool        `json:"allow_observers"`
	}
	var s shadow
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	out := defaultAccessConfig().Presence
	if s.Enabled != nil {
		out.Enabled = *s.Enabled
	}
	if s.Takeover != nil {
		out.Takeover = normalizeTakeoverPolicy(*s.Takeover)
	} else if s.LegacyConflictPolicy != nil {
		out.Takeover = normalizeTakeoverPolicy(*s.LegacyConflictPolicy)
		slog.Warn("presence.conflict_policy is deprecated; mapping it to presence.takeover",
			"conflict_policy", *s.LegacyConflictPolicy, "takeover", out.Takeover)
	}
	if s.IdleTimeout != nil {
		out.IdleTimeout = *s.IdleTimeout
	}
	if s.AllowObservers != nil {
		out.AllowObservers = *s.AllowObservers
	}
	*p = out
	return nil
}

// AccessConfig is the persisted access section of config.json.
type AccessConfig struct {
	Auth     AuthAccessConfig     `json:"auth"`
	Presence PresenceAccessConfig `json:"presence"`
}

// UnmarshalJSON starts from the defaults so an access section that only carries
// auth (or only some presence keys) keeps the documented defaults for the rest.
func (a *AccessConfig) UnmarshalJSON(data []byte) error {
	type shadow struct {
		Auth     *AuthAccessConfig     `json:"auth"`
		Presence *PresenceAccessConfig `json:"presence"`
	}
	var s shadow
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	out := defaultAccessConfig()
	if s.Auth != nil {
		trusted := s.Auth.TrustedProxies
		out.Auth = *s.Auth
		if trusted == nil {
			out.Auth.TrustedProxies = defaultTrustedProxies()
		}
	}
	if s.Presence != nil {
		out.Presence = *s.Presence
	}
	*a = out
	return nil
}

// releaseGrace is the fixed delay between the last session leaving a device and
// the device resource being released. It is short because the forwarding port
// must be freed for the next user; it only covers a page reload.
const releaseGrace = 10 * time.Second

// evictionTTL bounds how long a takeover notice is kept.
const evictionTTL = 2 * time.Minute

// defaultSignoutURL is the conventional oauth2-proxy sign-out endpoint. The
// sign-out action is always shown, so an empty signout_url falls back to it.
const defaultSignoutURL = "/oauth2/sign_out"

// defaultTrustedProxies trusts loopback so a reverse proxy on the same host
// works out of the box without exposing X-Forwarded-* to remote callers.
func defaultTrustedProxies() []string {
	return []string{"127.0.0.1/32", "::1/128"}
}

// defaultAccessConfig returns the defaults used when the section is missing or
// invalid.
func defaultAccessConfig() AccessConfig {
	return AccessConfig{
		Auth: AuthAccessConfig{
			TrustedProxies:  defaultTrustedProxies(),
			RequireIdentity: false,
			SignoutURL:      defaultSignoutURL,
		},
		Presence: PresenceAccessConfig{
			Enabled:        true,
			Takeover:       TakeoverAll,
			IdleTimeout:    IdleTimeout10m,
			AllowObservers: true,
		},
	}
}

// normalizeAccessConfig fills missing values from the defaults and trims
// whitespace in list fields.
func normalizeAccessConfig(cfg AccessConfig) AccessConfig {
	def := defaultAccessConfig()
	if cfg.Auth.TrustedProxies == nil {
		cfg.Auth.TrustedProxies = defaultTrustedProxies()
	}
	trimmed := make([]string, 0, len(cfg.Auth.TrustedProxies))
	for _, proxy := range cfg.Auth.TrustedProxies {
		if proxy = strings.TrimSpace(proxy); proxy != "" {
			trimmed = append(trimmed, proxy)
		}
	}
	cfg.Auth.TrustedProxies = trimmed
	cfg.Auth.SignoutURL = strings.TrimSpace(cfg.Auth.SignoutURL)
	if cfg.Auth.SignoutURL == "" {
		cfg.Auth.SignoutURL = defaultSignoutURL
	}
	if !cfg.Presence.Takeover.Valid() {
		// A typo must not fall back to the permissive default: fail closed so a
		// hand-edited config cannot silently open every device to takeover.
		slog.Warn("invalid presence.takeover, disabling takeover", "value", cfg.Presence.Takeover)
		cfg.Presence.Takeover = TakeoverNone
	}
	if !cfg.Presence.IdleTimeout.Valid() {
		cfg.Presence.IdleTimeout = def.Presence.IdleTimeout
	}
	return cfg
}

// ValidateAccessConfig checks user supplied values and returns an error
// describing the first problem.
func ValidateAccessConfig(cfg AccessConfig) error {
	if !cfg.Presence.Takeover.Valid() {
		return fmt.Errorf("invalid takeover: %s", cfg.Presence.Takeover)
	}
	if !cfg.Presence.IdleTimeout.Valid() {
		return fmt.Errorf("invalid idle_timeout: %s", cfg.Presence.IdleTimeout)
	}
	for _, proxy := range cfg.Auth.TrustedProxies {
		if _, err := parseCIDR(proxy); err != nil {
			return fmt.Errorf("invalid trusted_proxies entry %q: %w", proxy, err)
		}
	}
	signoutURL := strings.TrimSpace(cfg.Auth.SignoutURL)
	if signoutURL != "" && !validSignoutURL(signoutURL) {
		return fmt.Errorf("invalid signout_url: %s", signoutURL)
	}
	return nil
}

// validSignoutURL accepts relative paths and absolute http(s) URLs.
func validSignoutURL(raw string) bool {
	if strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") {
		return true
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// parseCIDR accepts either a bare IP (treated as a single host) or a CIDR.
func parseCIDR(value string) (*net.IPNet, error) {
	if strings.Contains(value, "/") {
		_, network, err := net.ParseCIDR(value)
		return network, err
	}
	ip := net.ParseIP(value)
	if ip == nil {
		return nil, fmt.Errorf("not an IP or CIDR")
	}
	bits := 32
	if ip.To4() == nil {
		bits = 128
	}
	return &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)}, nil
}

// compileTrustedProxies parses the configured list into networks.
func compileTrustedProxies(values []string) []*net.IPNet {
	out := make([]*net.IPNet, 0, len(values))
	for _, value := range values {
		network, err := parseCIDR(value)
		if err != nil {
			slog.Warn("ignoring invalid trusted proxy", "value", value, "error", err)
			continue
		}
		out = append(out, network)
	}
	return out
}

var accessConfigCache atomic.Pointer[AccessConfig]

// processAudience is the audience of the running process. The desktop app is a
// single-user client and does not use device presence, so the effective access
// configuration depends on it.
var processAudience atomic.Value

// SetAudience records the audience of the running process.
func SetAudience(audience Audience) {
	processAudience.Store(audience)
}

// currentAudience returns the audience of the running process, defaulting to
// the standalone server.
func currentAudience() Audience {
	if audience, ok := processAudience.Load().(Audience); ok && audience.Valid() {
		return audience
	}
	return AudienceServer
}

// ResetAccessConfigCache drops the cached configuration so the next read loads
// it from disk again. It is used when tests switch the config file.
func ResetAccessConfigCache() {
	accessConfigCache.Store(nil)
}

// getAccessConfig returns the effective configuration. The desktop app has no
// occupancy concept, so presence is always disabled there even when the stored
// configuration enables it (that value still applies to the standalone server).
func getAccessConfig() AccessConfig {
	cfg := storedAccessConfig()
	if currentAudience() == AudienceDesktop {
		cfg.Presence.Enabled = false
	}
	return cfg
}

// storedAccessConfig returns the configuration as persisted, loading and
// caching it from disk on first use.
func storedAccessConfig() AccessConfig {
	if cached := accessConfigCache.Load(); cached != nil {
		return *cached
	}
	cfg, err := loadConfig()
	if err != nil {
		slog.Warn("failed to load access config, using defaults", "error", err)
		def := defaultAccessConfig()
		accessConfigCache.Store(&def)
		return def
	}
	if cfg.Access == nil {
		def := defaultAccessConfig()
		accessConfigCache.Store(&def)
		return def
	}
	normalized := normalizeAccessConfig(*cfg.Access)
	if err := ValidateAccessConfig(normalized); err != nil {
		slog.Warn("invalid access config, using defaults", "error", err)
		def := defaultAccessConfig()
		accessConfigCache.Store(&def)
		return def
	}
	accessConfigCache.Store(&normalized)
	return normalized
}

// accessConfigUpdatedHook runs after every successful setAccessConfig. The
// cluster master installs it so relay lease IPs follow trusted_proxies changes
// without a restart.
var accessConfigUpdatedHook atomic.Value // stores func(AccessConfig)

// setAccessConfigHook installs the post-update hook. Passing nil removes it.
func setAccessConfigHook(fn func(AccessConfig)) {
	if fn == nil {
		accessConfigUpdatedHook.Store(func(AccessConfig) {})
		return
	}
	accessConfigUpdatedHook.Store(fn)
}

// runAccessConfigUpdatedHook invokes the installed hook if any.
func runAccessConfigUpdatedHook(cfg AccessConfig) {
	if fn, ok := accessConfigUpdatedHook.Load().(func(AccessConfig)); ok && fn != nil {
		fn(cfg)
	}
}

// setAccessConfig validates and persists the access configuration, then updates
// the in-memory cache without a restart.
func setAccessConfig(cfg AccessConfig) (AccessConfig, error) {
	if err := ValidateAccessConfig(cfg); err != nil {
		return AccessConfig{}, err
	}
	normalized := normalizeAccessConfig(cfg)
	if err := mutateConfig(func(app *appConfig) {
		app.Access = &normalized
	}); err != nil {
		return AccessConfig{}, err
	}
	accessConfigCache.Store(&normalized)
	if !normalized.Presence.Enabled {
		// Dropping the persisted sessions when occupancy is turned off keeps a
		// later re-enable from restoring sessions held before the switch.
		presenceManagerInstance.Flush()
	}
	runAccessConfigUpdatedHook(normalized)
	return normalized, nil
}

// Returns the stored access configuration (authentication and presence).
//
// Request: none
// Response: APIResponse{data: {config: AccessConfig, config_file: string = "/home/user/.config/uiautodev/config.json"}}
func accessConfigGetHandler(c echo.Context) error {
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data: map[string]any{
			"config":      storedAccessConfig(),
			"config_file": getConfigFile(),
		},
	}, "  ")
}

// Saves the access configuration used by the standalone server.
//
// Request: JSON AccessConfig
// Response: APIResponse{data: {config: AccessConfig, config_file: string = "/home/user/.config/uiautodev/config.json"}}
func accessConfigPutHandler(c echo.Context) error {
	var cfg AccessConfig
	if err := c.Bind(&cfg); err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{
			Code:    400,
			Message: "invalid request body: " + err.Error(),
		}, "  ")
	}
	saved, err := setAccessConfig(cfg)
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{
			Code:    400,
			Message: err.Error(),
		}, "  ")
	}
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data: map[string]any{
			"config":      saved,
			"config_file": getConfigFile(),
		},
	}, "  ")
}
