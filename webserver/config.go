package webserver

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/uiautodev/uiautodev/webserver/cluster"
	"github.com/uiautodev/uiautodev/webserver/emulator"
)

// TokenRole controls what an API token is allowed to do.
type TokenRole string

const (
	// TokenRoleAdmin tokens may take over devices that other users control when
	// the takeover policy allows admin or everyone takeover.
	TokenRoleAdmin TokenRole = "admin"
	// TokenRoleUser tokens may take over only when the takeover policy allows
	// everyone takeover.
	TokenRoleUser TokenRole = "user"
	// TokenRoleObserver tokens are read-only: they can view a device but never
	// control it, regardless of the takeover policy.
	TokenRoleObserver TokenRole = "observer"
)

// TokenRoleList lists every supported token role.
var TokenRoleList = []TokenRole{TokenRoleAdmin, TokenRoleUser, TokenRoleObserver}

// Valid reports whether the role is one of the supported values.
func (r TokenRole) Valid() bool {
	switch r {
	case TokenRoleAdmin, TokenRoleUser, TokenRoleObserver:
		return true
	default:
		return false
	}
}

// APIToken is a named credential that authenticates API and MCP requests. The
// token is stored in plain text so the settings page can show it again for
// copying; config.json is already the trust boundary for all other secrets.
type APIToken struct {
	ID    string    `json:"id" example:"1a2b3c4d5e6f7081"`
	Name  string    `json:"name" example:"CI"`
	Role  TokenRole `json:"role"`
	Token string    `json:"token" example:"ua-demo-token"`
}

const (
	// maxAPITokenNameLen bounds the user-visible token name.
	maxAPITokenNameLen = 64
	// apiTokenPrefix prefixes every generated token.
	apiTokenPrefix = "ua-"
	// legacyMCPTokenName is the name given to a token migrated from the old
	// single mcp_token field.
	legacyMCPTokenName = "MCP"
)

var (
	errTokenNameExists = errors.New("token name already exists")
	errTokenNotFound   = errors.New("token not found")
)

// PluginRecord is the persisted per-plugin state: the enabled flag, the display
// mode override plus the install metadata (version / source / sha256 /
// installed_at). A nil Enabled means the plugin has no explicit state and
// defaults to enabled; a nil Display means the manifest's display value wins.
type PluginRecord struct {
	Enabled     *bool        `json:"enabled,omitempty"`
	Display     *DisplayMode `json:"display,omitempty"`
	Version     string       `json:"version,omitempty"`
	Source      string       `json:"source,omitempty"`
	Sha256      string       `json:"sha256,omitempty"`
	InstalledAt *time.Time   `json:"installed_at,omitempty"`
}

// UnmarshalJSON accepts either the legacy bool form (e.g. {"a":false}) or the
// record object form so older config files keep loading after the migration.
func (r *PluginRecord) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && (data[0] == 't' || data[0] == 'f') {
		var enabled bool
		if err := json.Unmarshal(data, &enabled); err != nil {
			return err
		}
		r.Enabled = &enabled
		return nil
	}
	type alias PluginRecord
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	*r = PluginRecord(a)
	return nil
}

// DeviceMeta holds user-defined metadata for a device, keyed by device id in
// appConfig. It is an object (not a bare string) so new fields can be added
// later without breaking existing configs.
type DeviceMeta struct {
	Remark string `json:"remark,omitempty" example:"Work phone"`
	// WDAPort and WDAMJPEGPort override the WebDriverAgent HTTP and MJPEG ports
	// for iOS devices. Zero means the default (8100 / 9100).
	WDAPort      int `json:"wda_port,omitempty"`
	WDAMJPEGPort int `json:"wda_mjpeg_port,omitempty"`
	// WDABundleID overrides the WebDriverAgent runner bundle id launched on iOS
	// devices. Empty means the default runner bundle id.
	WDABundleID string `json:"wda_bundle_id,omitempty" example:"com.example.WebDriverAgentRunner"`
}

// MYTHost is one MYT (魔云腾) device host address.
type MYTHost struct {
	IP string `json:"ip" example:"192.168.10.200"`
}

// MYTConfig holds the MYT cloud-phone host configuration.
type MYTConfig struct {
	Hosts        []MYTHost `json:"hosts"`
	AutoDiscover bool      `json:"auto_discover" example:"true"`
}

// VersionCheckRecord caches the last upstream version check so the app queries
// the release service at most once per day (across restarts). LastCheckAt is
// the time of the last attempt, recorded even when the refresh failed, so an
// outage does not trigger a retry on every request. LatestVersion is the last
// successfully fetched version and is left untouched by failed attempts.
type VersionCheckRecord struct {
	LastCheckAt   *time.Time `json:"last_check_at,omitempty"`
	LatestVersion string     `json:"latest_version,omitempty"`
}

// OpenAIConfig holds the OpenAI-compatible provider settings persisted to disk.
type OpenAIConfig struct {
	BaseURL string `json:"base_url" example:"https://api.openai.com/v1"`
	APIKey  string `json:"api_key" example:"your-api-key"`
	Model   string `json:"model" example:"gpt-4o-mini"`
	// Proxy is an optional proxy URL (http, https, socks5 or socks5h) used for
	// provider requests. Empty means a direct connection.
	Proxy string `json:"proxy" example:"socks5://127.0.0.1:1080"`
}

// JevConfig holds the TypeSafe Jev (System One decision model) settings
// persisted to disk. Unlike OpenAI there is no versioned path convention, so
// the full decision endpoint is configured directly.
type JevConfig struct {
	// EndpointURL is the complete decision endpoint, e.g.
	// https://api.typesafe.ai/v1/systemone.
	EndpointURL string `json:"endpoint_url" example:"https://api.typesafe.ai/v1/systemone"`
	APIKey      string `json:"api_key" example:"sk-example"`
	Model       string `json:"model" example:"systemone"`
	// Proxy is an optional proxy URL (http, https, socks5 or socks5h) used for
	// provider requests. Empty means a direct connection.
	Proxy string `json:"proxy" example:"socks5://127.0.0.1:1080"`
}

// MarketAccount stores the device credential issued by the plugin registry's
// device login flow. The token is only ever sent to the registry API from the
// Go backend; it is never exposed to the web frontend.
type MarketAccount struct {
	Token string `json:"token"`
	// Source is the market source that issued the token. The credential is
	// only sent back to this source; changing plugin_market_source must not
	// leak it to another host.
	Source    string     `json:"source,omitempty"`
	UserID    int64      `json:"user_id,omitempty"`
	Login     string     `json:"login,omitempty"`
	Name      string     `json:"name,omitempty"`
	AvatarURL string     `json:"avatar_url,omitempty"`
	Points    int        `json:"points,omitempty"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

// appConfig is the application-level config persisted to disk. It holds the
// management password, the per-plugin records (enabled state plus install
// metadata) and the provider settings (OpenAI and Jev); further sections may be
// added here over time as the app grows.
type appConfig struct {
	Password           string                  `json:"password"`
	Plugins            map[string]PluginRecord `json:"plugins"`
	OpenAI             *OpenAIConfig           `json:"openai,omitempty"`
	Jev                *JevConfig              `json:"jev,omitempty"`
	PluginMarketSource string                  `json:"plugin_market_source,omitempty"`
	// MarketAccount is the signed-in plugin market account (device credential).
	MarketAccount *MarketAccount `json:"market_account,omitempty"`
	// JWTSecret is the base64-encoded signing key for JWT auth. It lives here so
	// it follows the same config dir as the rest of the app state (and honors
	// -config-dir isolation).
	JWTSecret string `json:"jwt_secret,omitempty"`
	// APITokens are the named credentials that authenticate API and MCP
	// requests. Each request acts as token:<id> with the token's display name.
	APITokens []APIToken `json:"api_tokens,omitempty"`
	// MCPToken is the legacy single MCP token. It is migrated into APITokens as
	// an admin token on load and then cleared.
	MCPToken string `json:"mcp_token,omitempty"`
	// DeviceMeta holds per-device user metadata (e.g. a remark) keyed by device id.
	DeviceMeta map[string]DeviceMeta `json:"device_meta,omitempty"`
	// VersionCheck caches the last upstream version check result.
	VersionCheck *VersionCheckRecord `json:"version_check,omitempty"`
	// Locale is the UI language selected in the app ("zh-CN" or "en-US"). Native
	// menus and dialogs use it so they match the web UI.
	Locale string `json:"locale,omitempty"`
	// Cluster holds master cluster state: registered slaves and adb relay
	// settings.
	Cluster *ClusterConfig `json:"cluster,omitempty"`
	// Access holds the identity and device presence settings.
	Access *AccessConfig `json:"access,omitempty"`
	// MyT holds the MYT cloud-phone host configuration.
	MyT *MYTConfig `json:"myt,omitempty"`
	// Emulator holds the Android/iOS emulator tool paths.
	Emulator *emulator.Config `json:"emulator,omitempty"`
	// HarmonyWireless holds saved HarmonyOS wireless debugging targets.
	HarmonyWireless *HarmonyWirelessConfig `json:"harmony_wireless,omitempty"`
}

// ClusterConfig is the persisted master-side cluster configuration.
type ClusterConfig struct {
	Slaves   map[string]cluster.SlaveRecord `json:"slaves,omitempty"`
	ADBRelay *cluster.ADBRelayConfig        `json:"adb_relay,omitempty"`
	// NodeID is this installation's stable cluster identity. It is generated on
	// first use and lets upstream masters detect aggregation cycles.
	NodeID string `json:"node_id,omitempty"`
}

const (
	// configFileName is the preferred config file going forward.
	configFileName = "config.json"
	// legacyConfigFileName is where older versions stored the config.
	legacyConfigFileName = "plugins_config.json"
)

var (
	configMu   sync.Mutex
	configFile string // explicit config path override (for tests)

	// apiTokensCache mirrors the persisted token list so authenticating a
	// request does not re-read and unmarshal config.json under configMu. It is
	// invalidated by every config write and by SetConfigFile, and revalidated
	// against the file's mtime/size so hand edits take effect without a restart.
	apiTokensCache        []APIToken
	apiTokensCacheValid   bool
	apiTokensCachePath    string
	apiTokensCacheModTime time.Time
	apiTokensCacheSize    int64
	apiTokensCacheExists  bool
)

// invalidateAPITokenCacheLocked drops the token cache. Caller must hold
// configMu.
func invalidateAPITokenCacheLocked() {
	apiTokensCache = nil
	apiTokensCacheValid = false
	apiTokensCachePath = ""
	apiTokensCacheModTime = time.Time{}
	apiTokensCacheSize = 0
	apiTokensCacheExists = false
}

// SetConfigFile overrides the config file path (for tests). Passing an empty
// string restores the default resolution under the user config dir.
func SetConfigFile(path string) {
	configMu.Lock()
	defer configMu.Unlock()
	configFile = path
	invalidateAPITokenCacheLocked()
	ResetAccessConfigCache()
}

// defaultConfigPaths returns the preferred and legacy config paths under the
// user config dir.
func defaultConfigPaths() (preferred, legacy string) {
	dir := GetUserConfigDir()
	return filepath.Join(dir, configFileName), filepath.Join(dir, legacyConfigFileName)
}

// resolveConfigPathLocked returns the effective path to read from or surface to
// users: an explicit override wins; otherwise an existing config.json, then an
// existing legacy plugins_config.json, then config.json for fresh setups.
// Caller must hold configMu.
func resolveConfigPathLocked() string {
	if configFile != "" {
		return configFile
	}
	preferred, legacy := defaultConfigPaths()
	if fileExists(preferred) {
		return preferred
	}
	if fileExists(legacy) {
		return legacy
	}
	return preferred
}

// writeConfigPathLocked returns the path config is persisted to: an explicit
// override when set, otherwise config.json (the preferred file going forward).
// Caller must hold configMu.
func writeConfigPathLocked() string {
	if configFile != "" {
		return configFile
	}
	preferred, _ := defaultConfigPaths()
	return preferred
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// saveConfigLocked writes cfg to path. Caller must hold configMu. After a
// successful write to the preferred config.json, the legacy file is removed so
// existing setups migrate to the new file.
func saveConfigLocked(path string, cfg appConfig) error {
	invalidateAPITokenCacheLocked()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		return err
	}
	if configFile == "" {
		_, legacy := defaultConfigPaths()
		if legacy != path && fileExists(legacy) {
			if err := os.Remove(legacy); err != nil {
				slog.Warn("failed to remove legacy config file", "path", legacy, "error", err)
			}
		}
	}
	return nil
}

// loadConfigLocked reads and normalizes the app config. Caller must hold
// configMu.
func loadConfigLocked() (appConfig, error) {
	path := resolveConfigPathLocked()
	var cfg appConfig
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return appConfig{Plugins: make(map[string]PluginRecord)}, nil
		}
		return appConfig{}, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return appConfig{}, err
	}
	if cfg.Plugins == nil {
		cfg.Plugins = make(map[string]PluginRecord)
	}
	normalizeAPITokens(&cfg)
	return cfg, nil
}

// loadConfig reads the app config from disk. A missing file yields an empty
// config. If only the legacy file exists it is read until the next save
// migrates it to config.json.
func loadConfig() (appConfig, error) {
	configMu.Lock()
	defer configMu.Unlock()
	return loadConfigLocked()
}

// mutateConfig loads, mutates and persists the app config under a single lock so
// concurrent writers cannot lose each other's updates.
func mutateConfig(mutate func(cfg *appConfig)) error {
	return mutateConfigIfChanged(func(cfg *appConfig) bool {
		mutate(cfg)
		return true
	})
}

// mutateConfigIfChanged persists the config only when mutate reports a change.
// Read-only updates (for example caching an unchanged points balance) must not
// rewrite a file that also holds password hashes and API tokens.
func mutateConfigIfChanged(mutate func(cfg *appConfig) bool) error {
	configMu.Lock()
	defer configMu.Unlock()
	cfg, err := loadConfigLocked()
	if err != nil {
		return err
	}
	if !mutate(&cfg) {
		return nil
	}
	return saveConfigLocked(writeConfigPathLocked(), cfg)
}

// saveConfig persists the app config to disk.
func saveConfig(cfg appConfig) error {
	configMu.Lock()
	defer configMu.Unlock()
	return saveConfigLocked(writeConfigPathLocked(), cfg)
}

// getConfigFile returns the effective config file path (where existing config
// currently lives, otherwise the preferred config.json). It is exposed so the
// UI can tell users where to edit settings such as the password.
func getConfigFile() string {
	configMu.Lock()
	defer configMu.Unlock()
	return resolveConfigPathLocked()
}

// loadOrCreateJWTSecret returns the JWT signing key, generating and persisting a
// new random one (base64-encoded) when the config has none.
func loadOrCreateJWTSecret() ([]byte, error) {
	configMu.Lock()
	defer configMu.Unlock()

	cfg, err := loadConfigLocked()
	if err != nil {
		return nil, err
	}
	if cfg.JWTSecret != "" {
		secret, err := base64.StdEncoding.DecodeString(cfg.JWTSecret)
		if err == nil {
			return secret, nil
		}
		slog.Warn("invalid JWT secret in config, regenerating", "error", err)
	}

	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, fmt.Errorf("generate jwt secret: %w", err)
	}
	cfg.JWTSecret = base64.StdEncoding.EncodeToString(secret)
	if err := saveConfigLocked(writeConfigPathLocked(), cfg); err != nil {
		return nil, fmt.Errorf("persist jwt secret: %w", err)
	}
	slog.Info("JWT secret generated and saved", "path", writeConfigPathLocked())
	return secret, nil
}

// loadOrCreateNodeID returns this node's stable cluster identity, generating and
// persisting a random one on first use. It is reported to upstream masters so
// nested device aggregation can detect cycles.
func loadOrCreateNodeID() (string, error) {
	configMu.Lock()
	defer configMu.Unlock()

	cfg, err := loadConfigLocked()
	if err != nil {
		return "", err
	}
	if cfg.Cluster != nil && cfg.Cluster.NodeID != "" {
		return cfg.Cluster.NodeID, nil
	}

	buf := make([]byte, 6)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate node id: %w", err)
	}
	nodeID := hex.EncodeToString(buf)
	if cfg.Cluster == nil {
		cfg.Cluster = &ClusterConfig{}
	}
	cfg.Cluster.NodeID = nodeID
	if err := saveConfigLocked(writeConfigPathLocked(), cfg); err != nil {
		return "", fmt.Errorf("persist node id: %w", err)
	}
	return nodeID, nil
}

// getOpenAIConfig returns the persisted OpenAI provider settings. A nil section
// is treated as an empty configuration so callers can always read a value.
func getOpenAIConfig() (OpenAIConfig, error) {
	cfg, err := loadConfig()
	if err != nil {
		return OpenAIConfig{}, err
	}
	if cfg.OpenAI == nil {
		return OpenAIConfig{}, nil
	}
	return *cfg.OpenAI, nil
}

// updateOpenAIConfig persists the OpenAI provider settings to disk.
func updateOpenAIConfig(openAI OpenAIConfig) error {
	return mutateConfig(func(cfg *appConfig) {
		cfg.OpenAI = &openAI
	})
}

// getJevConfig returns the persisted Jev provider settings. A nil section is
// treated as an empty configuration so callers can always read a value.
func getJevConfig() (JevConfig, error) {
	cfg, err := loadConfig()
	if err != nil {
		return JevConfig{}, err
	}
	if cfg.Jev == nil {
		return JevConfig{}, nil
	}
	return *cfg.Jev, nil
}

// updateJevConfig persists the Jev provider settings to disk.
func updateJevConfig(jev JevConfig) error {
	return mutateConfig(func(cfg *appConfig) {
		cfg.Jev = &jev
	})
}

// getMarketSource returns the configured custom plugin market source, or an
// empty string when the default source is in use.
func getMarketSource() (string, error) {
	cfg, err := loadConfig()
	if err != nil {
		return "", err
	}
	return cfg.PluginMarketSource, nil
}

// setMarketSource persists the plugin market source. An empty url restores the
// default source.
func setMarketSource(url string) error {
	return mutateConfig(func(cfg *appConfig) {
		cfg.PluginMarketSource = url
	})
}

// getMarketAccount returns a copy of the signed-in market account. A missing
// account yields nil.
func getMarketAccount() (*MarketAccount, error) {
	cfg, err := loadConfig()
	if err != nil {
		return nil, err
	}
	if cfg.MarketAccount == nil {
		return nil, nil
	}
	account := *cfg.MarketAccount
	return &account, nil
}

// setMarketAccount persists the market account, replacing any previous one.
func setMarketAccount(account MarketAccount) error {
	return mutateConfig(func(cfg *appConfig) {
		cfg.MarketAccount = &account
	})
}

// clearMarketAccount removes the stored credential.
func clearMarketAccount() error {
	return mutateConfig(func(cfg *appConfig) {
		cfg.MarketAccount = nil
	})
}

// updateMarketPoints refreshes the cached balance without touching the token.
// It is a no-op when no account is signed in or the balance is unchanged.
func updateMarketPoints(points int) error {
	return mutateConfigIfChanged(func(cfg *appConfig) bool {
		if cfg.MarketAccount == nil || cfg.MarketAccount.Points == points {
			return false
		}
		now := time.Now()
		cfg.MarketAccount.Points = points
		cfg.MarketAccount.UpdatedAt = &now
		return true
	})
}

// apiTokenCharset is the alphabet used for generated API tokens.
const apiTokenCharset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

// generateAPIToken returns a random API token prefixed with "ua-".
func generateAPIToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	for i, v := range b {
		b[i] = apiTokenCharset[int(v)%len(apiTokenCharset)]
	}
	return apiTokenPrefix + string(b), nil
}

// newAPITokenID returns a random 16 character hex id for a token record.
func newAPITokenID() string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return hashShort("token")
	}
	return hex.EncodeToString(buf)
}

// normalizeAPITokens migrates the legacy single mcp_token field into an admin
// APIToken. It mutates the in-memory config only; migrateLegacyMCPToken
// persists the result on startup.
func normalizeAPITokens(cfg *appConfig) {
	legacy := strings.TrimSpace(cfg.MCPToken)
	cfg.MCPToken = ""
	if legacy == "" {
		return
	}
	for _, token := range cfg.APITokens {
		if token.Token == legacy {
			return
		}
	}
	name := legacyMCPTokenName
	for tokenNameExists(cfg.APITokens, name, "") {
		name += " (legacy)"
	}
	cfg.APITokens = append(cfg.APITokens, APIToken{
		ID:    "mcp-" + hashShort(legacy),
		Name:  name,
		Role:  TokenRoleAdmin,
		Token: legacy,
	})
}

// migrateLegacyMCPToken persists the legacy mcp_token migration performed by
// loadConfigLocked. It only writes when the file still has an mcp_token, so a
// read-only or externally mounted config is not rewritten on every start.
func migrateLegacyMCPToken() error {
	configMu.Lock()
	defer configMu.Unlock()

	data, err := os.ReadFile(resolveConfigPathLocked())
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var probe struct {
		MCPToken string `json:"mcp_token"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return err
	}
	if strings.TrimSpace(probe.MCPToken) == "" {
		return nil
	}
	cfg, err := loadConfigLocked()
	if err != nil {
		return err
	}
	return saveConfigLocked(writeConfigPathLocked(), cfg)
}

// tokenNameExists reports whether another token already uses name
// (case-insensitively), ignoring the record with excludeID.
func tokenNameExists(tokens []APIToken, name, excludeID string) bool {
	for _, token := range tokens {
		if token.ID == excludeID {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(token.Name), name) {
			return true
		}
	}
	return false
}

// apiTokensLocked returns a copy of the configured tokens, reading config.json
// only when the cache is cold or the file changed underneath it. Caller must
// hold configMu.
func apiTokensLocked() ([]APIToken, error) {
	path := resolveConfigPathLocked()
	if apiTokensCacheValid && apiTokensCachePath == path {
		info, statErr := os.Stat(path)
		switch {
		case statErr == nil && apiTokensCacheExists &&
			info.ModTime().Equal(apiTokensCacheModTime) && info.Size() == apiTokensCacheSize:
			return append([]APIToken(nil), apiTokensCache...), nil
		case os.IsNotExist(statErr) && !apiTokensCacheExists:
			return append([]APIToken(nil), apiTokensCache...), nil
		}
	}

	cfg, err := loadConfigLocked()
	if err != nil {
		return nil, err
	}
	apiTokensCache = append([]APIToken(nil), cfg.APITokens...)
	apiTokensCachePath = path
	apiTokensCacheValid = true
	if info, statErr := os.Stat(path); statErr == nil {
		apiTokensCacheExists = true
		apiTokensCacheModTime = info.ModTime()
		apiTokensCacheSize = info.Size()
	} else {
		apiTokensCacheExists = false
	}
	return append([]APIToken(nil), apiTokensCache...), nil
}

// getAPITokens returns the configured API tokens.
func getAPITokens() ([]APIToken, error) {
	configMu.Lock()
	defer configMu.Unlock()
	return apiTokensLocked()
}

// createAPIToken generates and persists a named token with the given role.
func createAPIToken(name string, role TokenRole) (APIToken, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return APIToken{}, errors.New("name is required")
	}
	if len(name) > maxAPITokenNameLen {
		return APIToken{}, errors.New("name is too long")
	}
	if !role.Valid() {
		return APIToken{}, errors.New("invalid role")
	}

	configMu.Lock()
	defer configMu.Unlock()

	cfg, err := loadConfigLocked()
	if err != nil {
		return APIToken{}, err
	}
	if tokenNameExists(cfg.APITokens, name, "") {
		return APIToken{}, errTokenNameExists
	}
	value, err := generateAPIToken()
	if err != nil {
		return APIToken{}, fmt.Errorf("generate api token: %w", err)
	}
	created := APIToken{
		ID:    newAPITokenID(),
		Name:  name,
		Role:  role,
		Token: value,
	}
	cfg.APITokens = append(cfg.APITokens, created)
	if err := saveConfigLocked(writeConfigPathLocked(), cfg); err != nil {
		return APIToken{}, err
	}
	return created, nil
}

// deleteAPIToken removes the token with the given id.
func deleteAPIToken(id string) error {
	configMu.Lock()
	defer configMu.Unlock()

	cfg, err := loadConfigLocked()
	if err != nil {
		return err
	}
	for i, token := range cfg.APITokens {
		if token.ID == id {
			cfg.APITokens = append(cfg.APITokens[:i], cfg.APITokens[i+1:]...)
			return saveConfigLocked(writeConfigPathLocked(), cfg)
		}
	}
	return errTokenNotFound
}

// updateAPITokenRole changes the role of the token with the given id.
func updateAPITokenRole(id string, role TokenRole) (APIToken, error) {
	if !role.Valid() {
		return APIToken{}, errors.New("invalid role")
	}
	configMu.Lock()
	cfg, err := loadConfigLocked()
	if err != nil {
		configMu.Unlock()
		return APIToken{}, err
	}
	var updated APIToken
	found := false
	for i := range cfg.APITokens {
		if cfg.APITokens[i].ID == id {
			cfg.APITokens[i].Role = role
			updated = cfg.APITokens[i]
			found = true
			break
		}
	}
	if !found {
		configMu.Unlock()
		return APIToken{}, errTokenNotFound
	}
	err = saveConfigLocked(writeConfigPathLocked(), cfg)
	configMu.Unlock()
	if err != nil {
		return APIToken{}, err
	}
	presenceManagerInstance.ApplyUserRoleChange("token:"+id, role)
	return updated, nil
}

// resetAPIToken generates a new secret for the token with the given id.
func resetAPIToken(id string) (APIToken, error) {
	configMu.Lock()
	cfg, err := loadConfigLocked()
	if err != nil {
		configMu.Unlock()
		return APIToken{}, err
	}
	var updated APIToken
	found := false
	for i := range cfg.APITokens {
		if cfg.APITokens[i].ID == id {
			value, err := generateAPIToken()
			if err != nil {
				configMu.Unlock()
				return APIToken{}, fmt.Errorf("generate api token: %w", err)
			}
			cfg.APITokens[i].Token = value
			updated = cfg.APITokens[i]
			found = true
			break
		}
	}
	if !found {
		configMu.Unlock()
		return APIToken{}, errTokenNotFound
	}
	err = saveConfigLocked(writeConfigPathLocked(), cfg)
	configMu.Unlock()
	if err != nil {
		return APIToken{}, err
	}
	presenceManagerInstance.ReleaseTokenSessions("token:" + id)
	return updated, nil
}

// findAPIToken returns the token record matching value, comparing every stored
// token in constant time so a timing side channel does not reveal a prefix.
func findAPIToken(value string) (APIToken, bool, error) {
	if value == "" {
		return APIToken{}, false, nil
	}
	configMu.Lock()
	defer configMu.Unlock()
	tokens, err := apiTokensLocked()
	if err != nil {
		return APIToken{}, false, err
	}
	var found APIToken
	matched := false
	for _, token := range tokens {
		if subtle.ConstantTimeCompare([]byte(token.Token), []byte(value)) == 1 && !matched {
			found = token
			matched = true
		}
	}
	return found, matched, nil
}

// getDeviceMetas returns the per-device metadata keyed by device id. A missing
// section yields an empty (non-nil) map.
func getDeviceMetas() (map[string]DeviceMeta, error) {
	cfg, err := loadConfig()
	if err != nil {
		return nil, err
	}
	if cfg.DeviceMeta == nil {
		return map[string]DeviceMeta{}, nil
	}
	return cfg.DeviceMeta, nil
}

// setDeviceMeta replaces the metadata for a device. An empty meta drops the
// device entry so the config stays clean.
func setDeviceMeta(deviceID string, meta DeviceMeta) error {
	return mutateConfig(func(cfg *appConfig) {
		if meta == (DeviceMeta{}) {
			delete(cfg.DeviceMeta, deviceID)
			return
		}
		if cfg.DeviceMeta == nil {
			cfg.DeviceMeta = make(map[string]DeviceMeta)
		}
		cfg.DeviceMeta[deviceID] = meta
	})
}

// deleteDeviceMeta removes the metadata for a device.
func deleteDeviceMeta(deviceID string) error {
	return mutateConfig(func(cfg *appConfig) {
		delete(cfg.DeviceMeta, deviceID)
	})
}

// getVersionCheck returns the persisted version check record, or an empty one
// when it has never been run.
func getVersionCheck() (VersionCheckRecord, error) {
	cfg, err := loadConfig()
	if err != nil {
		return VersionCheckRecord{}, err
	}
	if cfg.VersionCheck == nil {
		return VersionCheckRecord{}, nil
	}
	return *cfg.VersionCheck, nil
}

// setVersionCheck persists the version check record.
func setVersionCheck(rec VersionCheckRecord) error {
	return mutateConfig(func(cfg *appConfig) {
		cfg.VersionCheck = &rec
	})
}

const (
	LocaleChinese = "zh-CN"
	LocaleEnglish = "en-US"
)

// normalizeLocale maps a locale tag to one of the supported UI languages.
func normalizeLocale(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	switch {
	case strings.HasPrefix(value, "en"):
		return LocaleEnglish
	case strings.HasPrefix(value, "zh"):
		return LocaleChinese
	default:
		return ""
	}
}

// GetLocale returns the persisted UI language, defaulting to Chinese.
func GetLocale() string {
	cfg, err := loadConfig()
	if err != nil {
		return LocaleChinese
	}
	if locale := normalizeLocale(cfg.Locale); locale != "" {
		return locale
	}
	return LocaleChinese
}

// SetLocale persists the UI language selected in the frontend.
func SetLocale(value string) (string, error) {
	locale := normalizeLocale(value)
	if locale == "" {
		return "", fmt.Errorf("unsupported locale: %s", value)
	}
	if err := mutateConfig(func(cfg *appConfig) {
		cfg.Locale = locale
	}); err != nil {
		return "", err
	}
	return locale, nil
}

// getPluginRecords returns the persisted plugin records keyed by plugin id.
func getPluginRecords() (map[string]PluginRecord, error) {
	cfg, err := loadConfig()
	if err != nil {
		return nil, err
	}
	return cfg.Plugins, nil
}

// recordPluginInstall records or updates the install metadata for a plugin,
// preserving its enabled state.
func recordPluginInstall(id string, rec PluginRecord) error {
	return mutateConfig(func(cfg *appConfig) {
		cur := cfg.Plugins[id]
		cur.Version = rec.Version
		cur.Source = rec.Source
		cur.Sha256 = rec.Sha256
		cur.InstalledAt = rec.InstalledAt
		cfg.Plugins[id] = cur
	})
}

// setPluginDisplay persists the user's display preference for a plugin,
// preserving its enabled state and install metadata. Deleting the record (e.g.
// on uninstall) drops the preference and the manifest default applies again.
func setPluginDisplay(id string, display DisplayMode) error {
	return mutateConfig(func(cfg *appConfig) {
		rec := cfg.Plugins[id]
		value := display
		rec.Display = &value
		cfg.Plugins[id] = rec
	})
}

// setPluginEnabledStates persists the enabled state for the given plugin ids,
// preserving their install metadata.
func setPluginEnabledStates(states map[string]bool) error {
	return mutateConfig(func(cfg *appConfig) {
		for id, enabled := range states {
			rec := cfg.Plugins[id]
			v := enabled
			rec.Enabled = &v
			cfg.Plugins[id] = rec
		}
	})
}

// deletePluginRecord drops the record for a plugin, e.g. after it has been
// uninstalled.
func deletePluginRecord(id string) error {
	return mutateConfig(func(cfg *appConfig) {
		delete(cfg.Plugins, id)
	})
}
