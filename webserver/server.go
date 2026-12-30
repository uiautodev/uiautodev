package webserver

//go:generate go run ../cmd/generate-api-docs

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/uiautodev/uiautodev/version"
	"github.com/uiautodev/uiautodev/webserver/apidoc"
	"github.com/uiautodev/uiautodev/webserver/cluster"
	"github.com/uiautodev/uiautodev/webserver/device"

	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
)

type APIResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type APIDevice struct {
	Platform    string            `json:"platform" example:"android"`
	DeviceType  device.DeviceKind `json:"device_type,omitempty" example:"myt"`
	ID          string            `json:"id" example:"emulator-5554"`
	Props       map[string]any    `json:"props" example:"{\"serial\":\"emulator-5554\",\"model\":\"Pixel 7\"}"`
	Disabled    bool              `json:"disabled"`
	Meta        *DeviceMeta       `json:"meta,omitempty"`
	SlaveID     string            `json:"slave_id,omitempty" example:"slave-1"`
	SlaveName   string            `json:"slave_name,omitempty" example:"Office Mac mini"`
	Remote      bool              `json:"remote"`
	SlaveOnline bool              `json:"slave_online"`
	// Chain lists the cluster node IDs the device came through (see
	// cluster.Device.Chain); it is used to display nested aggregation and to
	// stop cycles.
	Chain []string `json:"chain,omitempty" example:"[\"office-master\"]"`
	// Occupancy is the device presence snapshot for the requesting identity.
	// It is omitted when presence management is disabled.
	Occupancy *Occupancy `json:"occupancy,omitempty"`
}

// deviceTypesForPlatform resolves a platform filter to the device types it
// covers. MYT cloud phones run Android and are exposed with platform android
// and device_type myt, so the android filter includes them. The legacy myt
// filter is still accepted as a deprecated alias that returns only MYT phones.
func deviceTypesForPlatform(platform string) ([]device.DeviceType, bool) {
	if platform == device.MyT.String() {
		return []device.DeviceType{device.MyT}, true
	}
	for _, deviceType := range allDeviceTypes() {
		if deviceType == device.MyT || deviceType.Platform() != platform {
			continue
		}
		if deviceType == device.Android {
			return []device.DeviceType{device.Android, device.MyT}, true
		}
		return []device.DeviceType{deviceType}, true
	}
	return nil, false
}

// invalidPlatformFilterMessage explains why a platform filter was rejected
// and lists the accepted values so API consumers and AI agents can retry.
func invalidPlatformFilterMessage(platform string) string {
	types := allDeviceTypes()
	names := make([]string, len(types))
	for i, deviceType := range types {
		names[i] = deviceType.String()
	}
	return fmt.Sprintf("invalid platform filter %q: valid platforms are %s", platform, strings.Join(names, ", "))
}

// remoteDeviceMatchesTypes reports whether a remote device belongs to one of
// the requested backend device types. Platform alone cannot distinguish the
// legacy myt filter from android because MYT cloud phones now report platform
// android with device_type myt.
func remoteDeviceMatchesTypes(deviceTypes []device.DeviceType, platform string, kind device.DeviceKind) bool {
	for _, deviceType := range deviceTypes {
		switch deviceType {
		case device.Android:
			if platform == device.Android.Platform() && kind != device.DeviceKindMyT {
				return true
			}
		case device.MyT:
			if kind == device.DeviceKindMyT {
				return true
			}
		default:
			if platform == deviceType.Platform() {
				return true
			}
		}
	}
	return false
}

// deviceManagerForType is a test seam for enumerating local devices.
var deviceManagerForType = device.NewDeviceManager

// newDeviceForInfo is a test seam for the full device probe used to classify
// devices whose list entry only carries a serial.
var newDeviceForInfo = device.NewDevice

// localDeviceInfoCacheTTL bounds how long a probe result is reused. The device
// stream rebuilds the list every few seconds, and probing each network Android
// device costs an `adb connect` plus a full property dump.
const localDeviceInfoCacheTTL = 60 * time.Second

type localDeviceInfoCacheEntry struct {
	info    device.DeviceInfo
	at      time.Time
	probing bool
}

// localDeviceInfoCache stores probe results by device ID. A failed probe is
// cached too, so an offline device is not probed on every list refresh.
var localDeviceInfoCache = struct {
	mu      sync.Mutex
	entries map[string]localDeviceInfoCacheEntry
	wg      sync.WaitGroup
}{entries: map[string]localDeviceInfoCacheEntry{}}

// probeLocalDevice returns the most recent info of a device whose list entry
// only carries a serial, and triggers a background refresh when the cached
// entry is missing or stale. List requests never wait on adb: probing a
// network device can take seconds to connect and read properties. Concurrent
// requests share one probe.
func probeLocalDevice(id string) (device.DeviceInfo, bool) {
	localDeviceInfoCache.mu.Lock()
	entry, ok := localDeviceInfoCache.entries[id]
	if ok && time.Since(entry.at) < localDeviceInfoCacheTTL {
		localDeviceInfoCache.mu.Unlock()
		return entry.info, entry.info.Props != nil
	}
	if !entry.probing {
		entry.probing = true
		localDeviceInfoCache.entries[id] = entry
		localDeviceInfoCache.wg.Add(1)
		go refreshLocalDeviceInfo(id)
	}
	localDeviceInfoCache.mu.Unlock()
	return entry.info, entry.info.Props != nil
}

func refreshLocalDeviceInfo(id string) {
	defer localDeviceInfoCache.wg.Done()
	info := device.DeviceInfo{}
	if dev, err := newDeviceForInfo(id); err != nil {
		slog.Debug("local device probe failed", "id", id, "error", err)
	} else {
		info = dev.Info()
	}
	localDeviceInfoCache.mu.Lock()
	localDeviceInfoCache.entries[id] = localDeviceInfoCacheEntry{info: info, at: time.Now()}
	localDeviceInfoCache.mu.Unlock()
}

// waitForLocalDeviceProbes waits for in-flight background probes. Tests use it
// to make the stale-while-revalidate cache deterministic.
func waitForLocalDeviceProbes() {
	localDeviceInfoCache.wg.Wait()
}

// resetLocalDeviceInfoCache drops cached probes. Tests use it to keep probe
// expectations independent of earlier cases.
func resetLocalDeviceInfoCache() {
	waitForLocalDeviceProbes()
	localDeviceInfoCache.mu.Lock()
	localDeviceInfoCache.entries = map[string]localDeviceInfoCacheEntry{}
	localDeviceInfoCache.mu.Unlock()
}

// buildDeviceList returns the devices of the given platforms, including the
// devices aggregated from the active cluster master.
func buildDeviceList(c echo.Context, deviceTypes []device.DeviceType) ([]APIDevice, error) {
	metas, _ := getDeviceMetas()
	filter := deviceAccessFrom(c)
	master := clusterMasterFrom(c)
	visited := parseVisitedNodeIDs(c)
	nodeID := ""
	if master != nil {
		nodeID = master.NodeID()
	}
	// A requester that already contains this node in its chain is this node
	// itself (or a cycle): local devices would be duplicates.
	localAllowed := nodeID == "" || !visited[nodeID]
	out := make([]APIDevice, 0)
	for _, deviceType := range deviceTypes {
		manager := deviceManagerForType(deviceType)
		if manager == nil {
			continue
		}
		serials, err := manager.ListSerials()
		if err != nil {
			return nil, fmt.Errorf("failed to retrieve devices: %w", err)
		}
		if !localAllowed {
			continue
		}
		for _, serial := range serials {
			props := map[string]any{
				"serial": serial,
			}
			prefix := "a-"
			switch deviceType {
			case device.IOS:
				prefix = "i-"
			case device.HarmonyOS:
				prefix = "h-"
			case device.Demo:
				prefix = "d-"
			case device.MyT:
				prefix = "m-"
			}
			id := prefix + serial
			if !filter.Allowed(id) {
				continue
			}
			disabled := false
			kind := device.DeviceKindForSerial(deviceType, serial)
			// MYT IDs carry the full container hash, and Android phones reached
			// over TCP can be Huawei CPH cloudphones: both need a property read
			// to classify, which the slim list entry cannot provide.
			if deviceType == device.MyT || (deviceType == device.Android && device.IsNetworkAndroidSerial(serial)) {
				if info, probed := probeLocalDevice(id); probed {
					if info.Props != nil {
						props = info.Props
					}
					disabled = info.Disabled
					if info.DeviceType != "" {
						kind = info.DeviceType
					}
				} else {
					// Do not claim "physical" without a probe: the serial alone
					// cannot tell a cloudphone from a phone.
					if deviceType == device.Android {
						kind = ""
					}
					slog.Debug("buildDeviceList: device kind unknown until probe finishes", "id", id)
				}
			}
			dev := APIDevice{Platform: deviceType.Platform(), DeviceType: kind, ID: id, Props: props, Disabled: disabled}
			if nodeID != "" {
				dev.Chain = []string{nodeID}
			}
			if meta, ok := metas[id]; ok {
				dev.Meta = &meta
			}
			applyOccupancy(c, &dev)
			out = append(out, dev)
		}
	}
	if master != nil {
		for _, remote := range master.RemoteDevicesFiltered("", visited) {
			props := remote.Props
			if props == nil {
				props = map[string]any{}
			}
			platform := device.NormalizePlatform(remote.Platform)
			kind := remote.DeviceType
			if kind == "" {
				kind = device.DeviceKindFromProps(platform, remote.ID, props)
			}
			if !remoteDeviceMatchesTypes(deviceTypes, platform, kind) || !filter.Allowed(remote.ID) {
				continue
			}
			dev := APIDevice{
				Platform:    platform,
				DeviceType:  kind,
				ID:          remote.ID,
				Props:       props,
				Disabled:    remote.Disabled,
				SlaveID:     remote.SlaveID,
				SlaveName:   remote.SlaveName,
				Remote:      true,
				SlaveOnline: remote.SlaveOnline,
				Chain:       remote.Chain,
			}
			if meta, ok := metas[remote.ID]; ok {
				dev.Meta = &meta
			}
			applyOccupancy(c, &dev)
			out = append(out, dev)
		}
	}
	return out, nil
}

// applyOccupancy attaches the presence snapshot of a device for the requesting
// identity. It is a no-op when presence management is disabled.
func applyOccupancy(c echo.Context, dev *APIDevice) {
	if !getAccessConfig().Presence.Enabled {
		return
	}
	identity, ok := identityFrom(c)
	if !ok {
		return
	}
	occ := presenceManagerInstance.Occupancy(dev.ID, &identity.Identity, "")
	dev.Occupancy = &occ
}

// Lists connected devices, optionally filtered by platform. MYT cloud phones
// run Android and are returned by the android filter with device_type "myt".
// The legacy myt filter is accepted as a deprecated alias that returns only
// MYT cloud phones.
//
// Request: query `platform`: `android`, `ios`, `harmony`, `demo` or deprecated alias `myt`
// Params: query platform: string enum(android,ios,harmony,demo,myt) "Optional platform filter; myt is a deprecated alias that returns only MYT cloud phones."
// Response: APIResponse{data: []APIDevice}
func devicesHandler(c echo.Context) error {
	platformFilter := c.QueryParam("platform")
	deviceTypes, ok := deviceTypesForPlatform(platformFilter)
	if !ok {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{
			Code:    400,
			Message: invalidPlatformFilterMessage(platformFilter),
		}, "  ")
	}

	result, err := buildDeviceList(c, deviceTypes)
	if err != nil {
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{
			Code:    500,
			Message: err.Error(),
		}, "  ")
	}

	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data:    result,
	}, "  ")
}

// deviceCacheOwner returns the cache identity of the caller. Without presence
// the device is cached by device ID only, matching the legacy behaviour.
func deviceCacheOwner(c echo.Context) string {
	if !presenceEnabled() {
		return ""
	}
	if identity, ok := identityFrom(c); ok {
		return identity.ID
	}
	return ""
}

// Returns the forwarding endpoint for a device: an adb endpoint for Android or
// a WDA/devicekit endpoint for iOS.
//
// Request: none
// Response: APIResponse<device.DeviceConnectInfo>
func deviceConnectHandler(c echo.Context) error {
	deviceId := c.Param("device_id")
	connectInfo, err := deviceManagerInstance.AcquireConnect(deviceId, deviceCacheOwner(c), deviceCacheTimeout())
	if err != nil {
		var lookup *deviceLookupError
		if errors.As(err, &lookup) {
			return c.JSONPretty(http.StatusBadRequest, APIResponse{
				Code:    400,
				Message: "invalid device: " + err.Error(),
			}, "  ")
		}
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{
			Code:    500,
			Message: "failed to connect device: " + err.Error(),
		}, "  ")
	}
	// MYT devices expose the cloud phone's external host IP and mapped ADB
	// port directly; rewriting it to this server's Host (or a cluster relay
	// host) would make the endpoint unreachable.
	if parsed, parseErr := device.ParseDeviceID(deviceId); parseErr == nil && parsed.Type == device.MyT {
		return c.JSONPretty(http.StatusOK, APIResponse{
			Code:    0,
			Message: "ok",
			Data:    connectInfo,
		}, "  ")
	}
	host := c.Request().Host
	if strings.Contains(host, ":") {
		host = strings.SplitN(host, ":", 2)[0]
	}
	port := connectInfo.Endpoint
	if strings.Contains(port, ":") {
		port = strings.SplitN(port, ":", 2)[1]
	}
	connectInfo.Endpoint = host + ":" + port
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data:    connectInfo,
	}, "  ")
}

// Releases the caller's forwarding connection for a device, for example the
// adb connect host:port handed out by GET /connect. Other users' connections
// and the presence sessions stay untouched; use DELETE /presence to leave the
// device.
//
// Request: none
// Response: APIResponse{code, message}
func deviceDeleteHandler(c echo.Context) error {
	deviceId := c.Param("device_id")
	// The cached endpoint is keyed like GET /connect caches it: per identity
	// when presence is enabled, device-only otherwise (desktop app).
	deviceManagerInstance.ReleaseOwner(deviceId, deviceCacheOwner(c))
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
	}, "  ")
}

// Returns one device with metadata and occupancy.
//
// Request: none
// Response: APIResponse{data: APIDevice}
func deviceInfoHandler(c echo.Context) error {
	deviceId := c.Param("device_id")
	if master := getActiveClusterMaster(); master != nil {
		if _, _, ok := cluster.ParseGlobalDeviceID(deviceId); ok {
			remote, found := master.Device(deviceId)
			if !found {
				return c.JSONPretty(http.StatusNotFound, APIResponse{Code: 404, Message: "device not found"}, "  ")
			}
			props := remote.Props
			if props == nil {
				props = map[string]any{}
			}
			platform := device.NormalizePlatform(remote.Platform)
			kind := remote.DeviceType
			if kind == "" {
				kind = device.DeviceKindFromProps(platform, remote.ID, props)
			}
			apiDevice := APIDevice{
				Platform:    platform,
				DeviceType:  kind,
				ID:          remote.ID,
				Props:       props,
				Disabled:    remote.Disabled,
				SlaveID:     remote.SlaveID,
				SlaveName:   remote.SlaveName,
				Remote:      true,
				SlaveOnline: remote.SlaveOnline,
			}
			if metas, err := getDeviceMetas(); err == nil {
				if meta, ok := metas[deviceId]; ok {
					apiDevice.Meta = &meta
				}
			}
			applyOccupancy(c, &apiDevice)
			return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok", Data: apiDevice}, "  ")
		}
	}
	dev, err := device.NewDevice(deviceId)
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{
			Code:    400,
			Message: "invalid device: " + err.Error(),
		}, "  ")
	}

	info := dev.Info()
	if info.Props == nil {
		return c.JSONPretty(http.StatusNotFound, APIResponse{
			Code:    404,
			Message: "device not found",
		}, "  ")
	}

	deviceIDInfo, _ := device.ParseDeviceID(deviceId)
	info.Platform = deviceIDInfo.Type.Platform()
	if info.DeviceType == "" {
		info.DeviceType = device.DeviceKindForSerial(deviceIDInfo.Type, deviceIDInfo.Serial)
	}

	apiDevice := APIDevice{
		Platform:   info.Platform,
		DeviceType: info.DeviceType,
		ID:         info.ID,
		Props:      info.Props,
		Disabled:   info.Disabled,
	}
	if metas, err := getDeviceMetas(); err == nil {
		if meta, ok := metas[deviceId]; ok {
			apiDevice.Meta = &meta
		}
	}
	applyOccupancy(c, &apiDevice)

	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data:    apiDevice,
	}, "  ")
}

// Returns the device screen size.
//
// Request: none
// Response: APIResponse<device.ScreenSize>
func deviceWindowSizeHandler(c echo.Context) error {
	deviceId := c.Param("device_id")
	dev, err := device.NewDevice(deviceId)
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{
			Code:    400,
			Message: "invalid device: " + err.Error(),
		}, "  ")
	}

	w, h, err := dev.GetScreenSize()
	if err != nil {
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{
			Code:    500,
			Message: "failed to get window size: " + err.Error(),
		}, "  ")
	}

	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data:    device.ScreenSize{Width: w, Height: h},
	}, "  ")
}

// Audience is the deployment mode of the process. The desktop app is a trusted
// single-user client, while the standalone server can be shared by many users.
type Audience string

const (
	AudienceDesktop Audience = "desktop"
	AudienceServer  Audience = "server"
)

// AudienceList lists every supported audience.
var AudienceList = []Audience{AudienceDesktop, AudienceServer}

// Valid reports whether the audience is one of the supported values.
func (a Audience) Valid() bool {
	for _, audience := range AudienceList {
		if a == audience {
			return true
		}
	}
	return false
}

// update global.d.ts if adding new fields here
type ServerConfig struct {
	DisableDeviceListing bool                `json:"disable_device_listing"`
	Version              string              `json:"version" example:"1.2.3"`
	BuildTime            string              `json:"build_time" example:"2026-01-15T08:00:00Z"`
	GitCommit            string              `json:"git_commit" example:"0123456789abcdef0123456789abcdef01234567"`
	ProxyLogPath         string              `json:"-"`        // Path to proxy log file, empty to disable
	AuthUsers            []string            `json:"-"`        // List of user:pass strings for auth
	JWTSecretBytes       []byte              `json:"-"`        // Derived secret, populated during server creation
	CORS                 bool                `json:"-"`        // Whether to enable CORS for cross-origin requests
	DisablePluginAuth    bool                `json:"-"`        // Whether plugin management requires no password (trusted desktop env)
	Audience             Audience            `json:"audience"` // App audience: desktop (wails) or server (standalone)
	NodeID               string              `json:"-"`        // Cluster node identity override (tests); empty means persisted config value
	APIToken             string              `json:"-"`        // Per-process token that guards cluster management routes (desktop, CORS enabled)
	ClusterStore         cluster.Store       `json:"-"`        // Cluster slave store override (tests); nil uses the config file
	TLSAddr              string              `json:"-"`        // HTTPS listen address (enables TLS when set)
	TLSCertFile          string              `json:"-"`        // Path to HTTPS certificate file (PEM)
	TLSKeyFile           string              `json:"-"`        // Path to HTTPS private key file (PEM)
	Quit                 func()              `json:"-"`        // Exits the desktop app after installing an update
	OnLocaleChange       func(string)        `json:"-"`        // Rebuilds native menus after the UI language changes
	StartIOSWDAWatcher   bool                `json:"-"`        // Starts WebDriverAgent for connected iOS devices in the background
	StartHarmonyWireless bool                `json:"-"`        // Reconnects saved HarmonyOS wireless targets in the background
	WhitelistFile        string              `json:"-"`        // Path to the device whitelist file (empty means all devices)
	BlacklistFile        string              `json:"-"`        // Path to the device blacklist file (empty means no blacklisted device)
	DeviceAccess         *DeviceAccessFilter `json:"-"`        // Loaded device filter; nil loads the list files above
	HideRemote           bool                `json:"-"`        // Hide Android devices connected over the network (adb connect ip:port); network devices are listed by default
}

var defaultServerConfig = ServerConfig{
	DisableDeviceListing: false,
	Version:              version.Version,
	Audience:             AudienceServer,
}

// Returns the server configuration and version metadata.
//
// Request: none
// Response: APIResponse{data: ServerConfig}
func configHandler(config ServerConfig) echo.HandlerFunc {
	return func(c echo.Context) error {
		return c.JSONPretty(http.StatusOK, APIResponse{
			Code:    0,
			Message: "ok",
			Data:    config,
		}, "  ")
	}
}

// setupMiddleware configures and applies middleware to the Echo instance
func setupMiddleware(e *echo.Echo, config ServerConfig) {
	// Server-Timing is registered first so it is the outermost middleware and
	// even panic/404 responses report how long the server spent on them.
	e.Use(serverTiming())

	// Recovery middleware to recover from panics
	e.Use(middleware.Recover())

	// Logger middleware to log HTTP requests (redacts token query params)
	e.Use(middleware.LoggerWithConfig(middleware.LoggerConfig{
		Format: `{"time":"${time_rfc3339_nano}","id":"${id}","remote_ip":"${remote_ip}",` +
			`"host":"${host}","method":"${method}","uri":"${custom}","user_agent":"${user_agent}",` +
			`"status":${status},"error":"${error}","latency":${latency},"latency_human":"${latency_human}"` +
			`,"bytes_in":${bytes_in},"bytes_out":${bytes_out}}` + "\n",
		CustomTagFunc: func(c echo.Context, buf *bytes.Buffer) (int, error) {
			return buf.WriteString(redactTokenQuery(c.Request().RequestURI))
		},
	}))

	// CORS middleware to allow cross-origin requests (opt-in via --cors).
	// Registered before the auth middleware so preflight OPTIONS requests are
	// answered without requiring credentials.
	if config.CORS {
		e.Use(middleware.CORSWithConfig(middleware.CORSConfig{
			AllowOriginFunc: func(origin string) (bool, error) {
				return true, nil
			},
			AllowMethods: []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions},
			AllowHeaders: []string{echo.HeaderOrigin, echo.HeaderContentType, echo.HeaderAccept, echo.HeaderAuthorization, apiTokenHeader},
			// The dashboard runs from a different origin in server mode, so
			// without this the Server Timing API would stay invisible there.
			ExposeHeaders: []string{serverTimingHeader},
		}))
	}

	// API tokens are resolved before login auth: a valid token authenticates the
	// request on its own, while unknown Bearer values fall through to JWT /
	// management session handling below.
	e.Use(apiTokenAuthMiddleware())

	// JWT cookie auth middleware - only enabled if AuthUsers is configured
	if len(config.AuthUsers) > 0 && config.JWTSecretBytes != nil { // pragma: allowlist secret
		e.Use(JWTAuthMiddleware(config.AuthUsers, config.JWTSecretBytes))
		slog.Info("JWT cookie auth enabled", "users", len(config.AuthUsers))
	}

	// Route parameters arrive percent-encoded; decode device and app IDs first
	// so the access filter, presence and handlers all match the same ID.
	e.Use(unescapeDevicePathParams())

	// Session-ID device paths are resolved to the underlying device ID before
	// the access filter and handlers run.
	e.Use(sessionPathMiddleware())

	// Device access lists are enforced after authentication so a rejected
	// caller cannot probe which IDs exist, and before presence so a hidden
	// device never creates a session.
	e.Use(deviceAccessMiddleware(config.DeviceAccess))
}

func CreateEchoServer() *echo.Echo {
	return CreateEchoServerWithConfig(defaultServerConfig)
}

func CreateEchoServerWithConfig(config ServerConfig) *echo.Echo {
	config.Version = version.Version
	config.BuildTime = version.BuildTime
	config.GitCommit = version.GitCommit
	if config.Audience == "" {
		config.Audience = AudienceServer
	}
	cleanupStaleAppPackages()

	// Load the device access list files before any route is registered so a
	// misconfigured path fails the start instead of leaving devices exposed.
	// Callers that want a graceful exit load the filter themselves and pass it
	// in DeviceAccess (the standalone server does that).
	if config.DeviceAccess == nil {
		filter, err := LoadDeviceAccessFilter(config.WhitelistFile, config.BlacklistFile)
		if err != nil {
			slog.Error("failed to load device access lists; refusing to start", "error", err)
			panic(err)
		}
		config.DeviceAccess = filter
	}
	config.DeviceAccess.hideRemote = config.HideRemote
	if whitelist, blacklist := config.DeviceAccess.counts(); whitelist > 0 || blacklist > 0 {
		slog.Info("device access list enabled", "whitelist", whitelist, "blacklist", blacklist)
	}

	configureUpdateClient(config)
	device.SetHideRemoteAndroid(config.HideRemote)
	if config.StartIOSWDAWatcher {
		device.StartIOSWDAWatcher(context.Background(), 0)
	}
	if config.StartHarmonyWireless {
		StartHarmonyWirelessReconnect()
	}

	configJSON, _ := json.Marshal(config)
	slog.Info("server config", "config", string(configJSON))

	// Initialize proxy logger if path is configured
	if config.ProxyLogPath != "" {
		if err := InitProxyLogger(config.ProxyLogPath); err != nil {
			slog.Error("Failed to initialize proxy logger", "error", err)
		} else {
			slog.Info("Proxy logger initialized", "path", config.ProxyLogPath)
		}
	}

	// Load JWT secret before middleware setup so it's available for route registration
	if len(config.AuthUsers) > 0 {
		jwtSecretBytes, err := loadOrCreateJWTSecret()
		if err != nil {
			// Auth is configured; refuse to start without a signing key to avoid running unauthenticated.
			slog.Error("failed to initialize JWT secret; refusing to start with auth enabled", "error", err)
			panic(err)
		}
		config.JWTSecretBytes = jwtSecretBytes // pragma: allowlist secret
	}

	// Migrate the legacy single mcp_token into a named admin API token. This
	// runs on every start (it is a no-op once migrated) so tokens survive even
	// when login auth is not enabled.
	if err := migrateLegacyMCPToken(); err != nil {
		slog.Error("failed to migrate legacy MCP token", "error", err)
	}
	applyMYTConfigFromDisk()
	applyEmulatorConfigFromDisk()

	e := echo.New()
	e.HideBanner = true
	e.HidePort = true

	// Setup middleware (recover, logger, jwt cookie auth)
	setupMiddleware(e, config)

	// Identity resolution runs after the optional JWT auth so it can reuse the
	// username it sets, then presence auto-sessions device requests.
	e.Use(identityMiddleware())
	// Every MCP caller (token, login, proxy or anonymous) must reach the tool
	// handlers with the resolved identity, and named tokens keep the old
	// mcp_token gate on /mcp/*.
	e.Use(mcpIdentityMiddleware())
	e.Use(mcpTokenGateMiddleware())
	device.SetStreamConnHook(RegisterStreamConn)
	device.SetStreamReadOnlyHook(StreamReadOnly)
	cluster.SetProxiedStreamHook(RegisterProxiedStreamConn)
	e.Use(legacyDeviceRedirectMiddleware())
	e.Use(sessionMiddleware())

	// Routes
	e.GET("/healthz", func(c echo.Context) error {
		return c.JSON(http.StatusOK, map[string]interface{}{"ok": true, "ts": time.Now().Unix()})
	})
	e.GET(serverConfigPath, configHandler(config))
	e.GET("/openapi.json", apidoc.Handler)
	e.GET("/api/v1/openapi.json", func(c echo.Context) error {
		return c.Redirect(http.StatusMovedPermanently, "/openapi.json")
	})
	e.GET(mePath, meHandler)
	e.PATCH(mePath, nicknamePatchHandler)
	// Deprecated: use PATCH /api/v1/me. Kept for backward compatibility.
	e.PUT(legacyMeNicknamePath, nicknamePatchHandler)
	e.PUT("/api/v1/me/avatar", avatarPutHandler)
	e.DELETE("/api/v1/me/avatar", avatarDeleteHandler)
	e.GET("/avatars/:id", avatarGetHandler)
	e.GET(settingsAccessPath, accessConfigGetHandler, managementAuthMiddleware(config))
	e.PUT(settingsAccessPath, accessConfigPutHandler, managementAuthMiddleware(config))
	e.GET("/api/v1/presence", presenceSnapshotHandler)
	e.PUT("/api/v1/presence", presenceBatchPutHandler)
	e.PUT("/api/v1/devices/:device_id/presence", presencePutHandler)
	e.DELETE("/api/v1/devices/:device_id/presence", presenceDeleteHandler)
	e.GET("/stream/sessions/:session_id", sessionEventsHandler)
	e.GET(settingsLocalePath, localeGetHandler())
	e.PUT(settingsLocalePath, localePutHandler(config))
	e.GET("/api/v1/version/latest", versionLatestHandler())
	e.GET("/api/v1/update", updateInfoHandler())
	e.POST("/api/v1/update", updateApplyHandler(), managementAuthMiddleware(config))
	e.GET("/api/v1/update/status", updateStatusHandler())
	e.GET("/api/v1/update/releases", updateReleasesHandler())
	e.POST("/api/v1/server/quit", serverQuitHandler(config), managementAuthMiddleware(config))
	e.POST("/api/v1/cluster/upgrade", clusterUpgradeHandler(config))
	e.GET("/api/v1/tokens", tokensListHandler, managementAuthMiddleware(config))
	e.POST("/api/v1/tokens", tokensCreateHandler, managementAuthMiddleware(config))
	e.PATCH("/api/v1/tokens/:token_id", tokensPatchHandler, managementAuthMiddleware(config))
	e.PUT("/api/v1/tokens/:token_id/token", tokensResetHandler, managementAuthMiddleware(config))
	e.DELETE("/api/v1/tokens/:token_id", tokensDeleteHandler, managementAuthMiddleware(config))
	e.GET("/api/v1/users", usersListHandler, managementAuthMiddleware(config))
	e.PATCH("/api/v1/users/:user_id", usersPatchHandler, managementAuthMiddleware(config))
	e.PUT("/api/v1/users/:user_id/token", usersResetTokenHandler, managementAuthMiddleware(config))
	if !config.DisableDeviceListing {
		e.GET("/api/v1/devices", devicesHandler)
		e.GET("/stream/devices", deviceListStreamHandler)
	}
	e.GET(harmonyWirelessPath, harmonyWirelessListHandler)
	e.POST(harmonyWirelessPath, harmonyWirelessConnectHandler)
	e.DELETE(harmonyWirelessTargetPath, harmonyWirelessDisconnectHandler)
	e.GET("/api/v1/devices/:device_id", deviceInfoHandler)
	e.GET("/api/v1/devices/:device_id/meta", deviceMetaGetHandler)
	e.PUT("/api/v1/devices/:device_id/meta", deviceMetaPutHandler)
	e.DELETE("/api/v1/devices/:device_id/meta", deviceMetaDeleteHandler)
	e.GET("/api/v1/devices/:device_id/screenshot", deviceScreenshotHandler)
	e.GET("/api/v1/devices/:device_id/screens", deviceScreensHandler)
	e.GET("/api/v1/devices/:device_id/clipboard", deviceClipboardGetHandler)
	e.PUT("/api/v1/devices/:device_id/clipboard", deviceClipboardPutHandler)
	e.PUT("/api/v1/devices/:device_id/location", deviceLocationPutHandler)
	e.DELETE("/api/v1/devices/:device_id/location", deviceLocationDeleteHandler)
	e.GET("/api/v1/devices/:device_id/settings", deviceSettingsGetHandler)
	e.PATCH("/api/v1/devices/:device_id/settings", deviceSettingsPatchHandler)
	e.GET("/api/v1/devices/:device_id/window/size", deviceWindowSizeHandler)
	e.GET("/api/v1/devices/:device_id/encoders", deviceEncodersHandler)
	e.GET("/api/v1/devices/:device_id/apps", appsListHandler)
	e.POST("/api/v1/devices/:device_id/apps", appInstallHandler)
	e.GET("/api/v1/devices/:device_id/tasks", deviceTasksListHandler)
	e.GET("/api/v1/tasks", tasksListHandler)
	e.GET("/api/v1/tasks/:task_id", taskGetHandler)
	e.GET("/api/v1/devices/:device_id/apps/current", appCurrentHandler)
	e.POST("/api/v1/devices/:device_id/apps/:app_id/start", appStartHandler)
	e.POST("/api/v1/devices/:device_id/apps/:app_id/stop", appStopHandler)
	e.DELETE("/api/v1/devices/:device_id/apps/:app_id", appUninstallHandler)
	e.GET(deviceUITreePath, deviceUITreeHandler)
	e.GET("/api/v1/devices/:device_id/connect", deviceConnectHandler)
	e.DELETE("/api/v1/devices/:device_id/connect", deviceDeleteHandler)
	e.GET("/api/v1/devices/:device_id/files", deviceFilesGetHandler)
	e.GET("/api/v1/devices/:device_id/files/*", deviceFilesGetHandler)
	e.PUT("/api/v1/devices/:device_id/files/*", deviceFilesPutHandler)
	e.DELETE("/api/v1/devices/:device_id/files/*", deviceFilesDeleteHandler)
	e.PUT("/api/v1/devices/:device_id/directories/*", deviceDirectoriesPutHandler)
	e.POST("/api/v1/devices/:device_id/shell", deviceShellHandler)
	e.POST(deviceActionTapPath, deviceTapHandler)
	e.POST(deviceActionLongPressPath, deviceLongPressHandler)
	e.POST(deviceActionSwipePath, deviceSwipeHandler)
	e.POST(deviceActionPressKeyPath, devicePressKeyHandler)
	// Deprecated: use /actions/press-key. Kept for backward compatibility.
	e.POST(deviceActionPressKeyLegacyPath, devicePressKeyHandler)
	e.POST(deviceActionInputTextPath, deviceInputTextHandler)
	// Deprecated: use /actions/input-text. Kept for backward compatibility.
	e.POST(deviceActionInputTextLegacyPath, deviceInputTextHandler)
	e.POST(deviceActionClearTextPath, deviceClearTextHandler)
	// Deprecated: use /actions/clear-text. Kept for backward compatibility.
	e.POST(deviceActionClearTextLegacyPath, deviceClearTextHandler)
	e.POST(deviceActionOpenURLPath, deviceOpenURLHandler)
	// Deprecated: use /actions/open-url. Kept for backward compatibility.
	e.POST(deviceActionOpenURLLegacyPath, deviceOpenURLHandler)
	e.GET("/stream/devices/:device_id/screen/scrcpy", device.WSScrcpyHandler)
	e.GET("/stream/devices/:device_id/screen/mjpeg", device.MJPEGHandler)
	e.GET("/stream/devices/:device_id/screen/frames", device.WSScreenFramesHandler)
	e.GET("/stream/devices/:device_id/terminal", device.WSTerminalHandler)
	// UI tree routes
	e.POST(uiXPathQueryPath, uiXPathQueryHandler)
	// Deprecated: use /ui/xpath-query. Kept for backward compatibility.
	e.POST(uiXPathQueryLegacyPath, uiXPathQueryHandler)
	e.POST("/api/v1/ui/xml", uiXMLHandler)
	e.Any("/proxy/request/*", proxyRequestHandler)
	e.Any("/proxy/devices/:device_id/:socket_addr/*", deviceProxyHandler)
	mcpHandler := echo.WrapHandler(buildSSEServer(config.DisableDeviceListing))
	// Only register /mcp/* (not the exact /mcp path) so the standalone server's
	// frontend /mcp page route is not shadowed. All MCP endpoints live under
	// /mcp/ (sse, message, http).
	e.Any("/mcp/*", mcpHandler)
	// e.Any("/proxy/*", echo.WrapHandler(http.HandlerFunc(handleProxy)))

	// Plugin routes
	e.GET("/api/v1/plugins", pluginsHandler)
	e.POST("/api/v1/plugins", pluginInstallHandler, managementAuthMiddleware(config))
	e.GET("/api/v1/plugins/auth", managementAuthStatusHandler)
	e.POST("/api/v1/plugins/auth", managementAuthLoginHandler)
	e.POST("/api/v1/plugins/auth/setup", managementAuthSetupHandler)
	e.PUT("/api/v1/plugins/:plugin_id", pluginUpdateHandler, managementAuthMiddleware(config))
	e.DELETE("/api/v1/plugins/:plugin_id", pluginUninstallHandler, managementAuthMiddleware(config))

	// Plugin market routes (client side of the registry, guarded by management auth)
	e.GET("/api/v1/market/plugins", marketListHandler(), managementAuthMiddleware(config))
	e.POST("/api/v1/market/plugins/:plugin_id/install", marketInstallHandler(), managementAuthMiddleware(config))
	e.GET(settingsMarketPath, marketSourceGetHandler(), managementAuthMiddleware(config))
	e.PUT(settingsMarketPath, marketSourcePutHandler(), managementAuthMiddleware(config))

	// Plugin market account (device login flow against the registry)
	e.POST("/api/v1/account/login", accountLoginStartHandler(config.Audience), managementAuthMiddleware(config))
	e.GET("/api/v1/account/login", accountLoginStatusHandler(), managementAuthMiddleware(config))
	e.DELETE("/api/v1/account/login", accountLoginCancelHandler(), managementAuthMiddleware(config))
	e.GET("/api/v1/account", accountGetHandler(), managementAuthMiddleware(config))
	e.POST("/api/v1/account/logout", accountLogoutHandler(), managementAuthMiddleware(config))

	// OpenAI provider config routes (guarded by the same management auth)
	e.GET(settingsOpenAIPath, openaiConfigGetHandler, managementAuthMiddleware(config))
	e.PUT(settingsOpenAIPath, openaiConfigPutHandler, managementAuthMiddleware(config))
	e.POST("/api/v1/openai/models", openaiModelsHandler, managementAuthMiddleware(config))
	// Chat completions proxy for plugins (open to plugins, no session token).
	e.POST("/api/v1/openai/chat/completions", openAIChatCompletionsHandler)

	// Jev provider config routes (guarded by the same management auth)
	e.GET(settingsJevPath, jevConfigGetHandler, managementAuthMiddleware(config))
	e.PUT(settingsJevPath, jevConfigPutHandler, managementAuthMiddleware(config))
	// MYT cloud-phone host config (guarded by the same management auth)
	e.GET(settingsMytPath, mytConfigGetHandler, managementAuthMiddleware(config))
	e.PUT(settingsMytPath, mytConfigPutHandler, managementAuthMiddleware(config))
	// Emulator management (guarded by the same management auth). Updating
	// executable paths requires a management session rather than an API token.
	emulatorAuth := emulatorAuthMiddleware(config)
	e.GET("/api/v1/emulator/config", emulatorConfigGetHandler, emulatorAuth)
	e.PUT("/api/v1/emulator/config", emulatorConfigPutHandler, managementAuthMiddleware(config))
	e.GET("/api/v1/emulators", emulatorsListHandler, emulatorAuth)
	e.POST("/api/v1/emulators", emulatorCreateHandler, emulatorAuth)
	e.POST("/api/v1/emulators/:id/start", emulatorStartHandler, emulatorAuth)
	e.POST("/api/v1/emulators/:id/stop", emulatorStopHandler, emulatorAuth)
	e.POST("/api/v1/emulators/:id/reset", emulatorResetHandler, emulatorAuth)
	e.DELETE("/api/v1/emulators/:id", emulatorDeleteHandler, emulatorAuth)
	// Jev decision proxy for plugins (open to plugins, no session token).
	e.POST("/api/v1/jev/decisions", jevDecisionsHandler)

	// Serve plugin runtime type declarations and schema
	e.GET("/plugin-runtime.d.ts", serveRuntimeDTS)
	e.GET("/plugin.schema.json", servePluginSchema)

	// Serve plugin runtime JS (must be registered before the catch-all)
	e.GET("/plugins/:id/__runtime.js", func(c echo.Context) error {
		return GetPluginManager().serveRuntimeJS(c, c.Param("id"))
	})

	// Serve plugin static files from multiple directories (catch-all)
	e.GET("/plugins/:id/*", GetPluginManager().FileHandler())

	if previous := getActiveClusterMaster(); previous != nil {
		previous.Close()
	}
	setActiveClusterMaster(nil)
	device.RegisterRemoteDeviceResolver(nil)

	// Every node is a cluster master so it can aggregate slaves and be used as
	// a slave by an upstream master at the same time. The slave inventory
	// endpoint stays available for push-mode upstream masters.
	store := config.ClusterStore
	if store == nil {
		store = newClusterStore()
	}
	// The cluster relay honors X-Forwarded-For only from these proxies when it
	// records the source IP of a /connect request. Installing them here keeps
	// the relay in sync with the identity middleware's trusted proxy list, and
	// a later PUT /api/v1/settings/access refreshes it through the hook.
	cluster.SetTrustedProxies(compileTrustedProxies(getAccessConfig().Auth.TrustedProxies))
	setAccessConfigHook(func(cfg AccessConfig) {
		cluster.SetTrustedProxies(compileTrustedProxies(cfg.Auth.TrustedProxies))
	})
	master := cluster.NewMaster(store, cluster.MasterConfig{
		Version:        version.Version,
		NodeID:         resolveNodeID(config.NodeID),
		Relay:          getClusterADBRelayConfig(),
		OnSlaveOffline: releaseOfflineSlaveSessions,
	})
	setActiveClusterMaster(master)
	device.RegisterRemoteDeviceResolver(master.ResolveDevice)
	// Handlers read the master from the request context so multiple servers can
	// coexist in one process (tests) without fighting over the global.
	e.Use(clusterContextMiddleware(master))
	clusterAuth := managementAuthMiddleware(config)
	if config.APIToken != "" {
		// The desktop server is CORS-enabled and has no management password, so
		// any web origin could otherwise mutate cluster settings. Require the
		// per-process token that is only available through the Wails bridge.
		clusterAuth = requireAPIToken(config.APIToken, clusterAuth)
	}
	master.RegisterRoutes(e, clusterAuth)
	e.Use(master.DeviceRouteMiddleware())
	e.GET("/api/v1/cluster/devices", clusterDevicesHandler(config.DisableDeviceListing))
	e.GET("/api/v1/cluster/info", clusterInfoHandler())
	return e
}

// apiTokenHeader carries the per-process desktop API token.
const apiTokenHeader = "X-Uiautodev-Token"

// requireAPIToken wraps next (which may be nil) with a constant-time token check
// for state-changing requests. Reads stay open so the settings page can poll
// before the desktop token has been loaded.
func requireAPIToken(token string, next echo.MiddlewareFunc) echo.MiddlewareFunc {
	return func(handler echo.HandlerFunc) echo.HandlerFunc {
		guarded := func(c echo.Context) error {
			switch c.Request().Method {
			case http.MethodGet, http.MethodHead, http.MethodOptions:
				return handler(c)
			}
			got := c.Request().Header.Get(apiTokenHeader)
			if subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
				return c.JSONPretty(http.StatusUnauthorized, APIResponse{
					Code:    401,
					Message: "unauthorized: valid api token required",
				}, "  ")
			}
			return handler(c)
		}
		if next == nil {
			return guarded
		}
		return next(guarded)
	}
}

// CloseCluster closes the active cluster master (tunnel sessions, direct-slave
// pollers and adb relay listeners).
func CloseCluster() {
	if master := getActiveClusterMaster(); master != nil {
		master.Close()
	}
}

const clusterMasterContextKey = "cluster-master"

// clusterContextMiddleware makes the server's own master available to handlers.
func clusterContextMiddleware(master *cluster.Master) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			c.Set(clusterMasterContextKey, master)
			return next(c)
		}
	}
}

// clusterMasterFrom returns the master serving the current request, falling back
// to the process-wide master for handlers invoked outside a server.
func clusterMasterFrom(c echo.Context) *cluster.Master {
	if master, ok := c.Get(clusterMasterContextKey).(*cluster.Master); ok {
		return master
	}
	return getActiveClusterMaster()
}

// resolveNodeID returns the cluster node identity, generating and persisting one
// when no override is provided.
func resolveNodeID(override string) string {
	if override != "" {
		return override
	}
	nodeID, err := loadOrCreateNodeID()
	if err != nil {
		slog.Warn("cluster: failed to load node id", "error", err)
		return ""
	}
	return nodeID
}

// ClusterNodeID returns the local node identity. It is read from the active
// master when one exists (so tests that override the id stay consistent), and
// otherwise resolved from the persisted config.
func ClusterNodeID() string {
	if master := getActiveClusterMaster(); master != nil {
		return master.NodeID()
	}
	return resolveNodeID("")
}

// Returns this node's cluster identity.
//
// Request: none
// Response: APIResponse<{node_id: string = "office-master", is_master: boolean, version: string = "1.2.3"}>
func clusterInfoHandler() echo.HandlerFunc {
	return func(c echo.Context) error {
		nodeID := ""
		if master := clusterMasterFrom(c); master != nil {
			nodeID = master.NodeID()
		}
		return c.JSON(http.StatusOK, APIResponse{
			Code:    0,
			Message: "ok",
			Data: map[string]any{
				"node_id":   nodeID,
				"is_master": true,
				"version":   version.Version,
			},
		})
	}
}

// parseVisitedNodeIDs reads the comma separated `visited` query parameter that
// upstream masters use to prevent aggregation cycles.
func parseVisitedNodeIDs(c echo.Context) map[string]bool {
	raw := c.QueryParam("visited")
	if raw == "" {
		return nil
	}
	out := make(map[string]bool)
	for _, id := range strings.Split(raw, ",") {
		if id = strings.TrimSpace(id); id != "" {
			out[id] = true
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func generateSelfSignedCert() (tls.Certificate, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("generate key: %w", err)
	}

	template := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject: pkix.Name{
			Organization: []string{"Uiautodev Self-Signed"},
		},
		NotBefore: time.Now(),
		NotAfter:  time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:  x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{
			x509.ExtKeyUsageServerAuth,
		},
	}

	certDER, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("create certificate: %w", err)
	}

	return tls.Certificate{
		Certificate: [][]byte{certDER},
		PrivateKey:  key, // pragma: allowlist secret
	}, nil
}

func startRedirectServer(httpAddr, httpsAddr string) {
	_, httpsPort, err := net.SplitHostPort(httpsAddr)
	if err != nil {
		slog.Error("invalid TLS listen address", "addr", httpsAddr, "err", err)
		return
	}
	redirectSrv := &http.Server{
		Addr: httpAddr,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hostname, _, err := net.SplitHostPort(r.Host)
			if err != nil {
				hostname = r.Host
			}
			target := "https://" + hostname + ":" + httpsPort + r.URL.RequestURI()
			http.Redirect(w, r, target, http.StatusTemporaryRedirect)
		}),
	}
	slog.Info("HTTP redirect server listening", "addr", httpAddr, "to", httpsAddr)
	if err := redirectSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		slog.Error("HTTP redirect server error", "err", err)
	}
}

func StartWithConfig(e *echo.Echo, httpAddr string, cfg ServerConfig) error {
	if cfg.TLSAddr != "" {
		// Start HTTP redirect server on httpAddr
		if httpAddr != "" {
			go startRedirectServer(httpAddr, cfg.TLSAddr)
		}

		if cfg.TLSCertFile != "" && cfg.TLSKeyFile != "" {
			slog.Info("HTTPS server listening", "addr", cfg.TLSAddr)
			return e.StartTLS(cfg.TLSAddr, cfg.TLSCertFile, cfg.TLSKeyFile)
		}
		cert, err := generateSelfSignedCert()
		if err != nil {
			return fmt.Errorf("generate self-signed cert: %w", err)
		}
		slog.Info("HTTPS server (self-signed cert) listening", "addr", cfg.TLSAddr)
		server := &http.Server{
			Addr:    cfg.TLSAddr,
			Handler: e,
			TLSConfig: &tls.Config{
				Certificates: []tls.Certificate{cert},
			},
		}
		return e.StartServer(server)
	}
	slog.Info("HTTP server listening", "addr", httpAddr)
	return e.Start(httpAddr)
}

// Returns a shutdown function that gracefully stops the server.
func StartHTTPServer(addr string) func() error {
	e := CreateEchoServer()
	// Start server
	go func() {
		log.Println("HTTP API (echo) listening on", addr)
		if err := e.Start(addr); err != nil && err != http.ErrServerClosed {
			log.Println("echo server error:", err)
		}
	}()

	// Return shutdown function
	return func() error {
		log.Println("Manually shutting down HTTP API server...")
		if master := getActiveClusterMaster(); master != nil {
			master.Close()
		}
		CloseProxyLogger()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return e.Shutdown(ctx)
	}
}
