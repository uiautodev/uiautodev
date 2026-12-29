export interface DeviceMeta {
    remark?: string;
    wda_port?: number;
    wda_mjpeg_port?: number;
    wda_bundle_id?: string;
}

export interface APIDevice {
    platform: string;
    device_type?: string;
    id: string;
    props: {
        serial: string;
        model?: string;
        product_type?: string;
        product?: string;
        os_version?: string;
        [key: string]: any;
    };
    disabled: boolean;
    meta?: DeviceMeta;
    slave_id?: string;
    slave_name?: string;
    remote?: boolean;
    slave_online?: boolean;
    chain?: string[];
    occupancy?: Occupancy;
}

/**
 * Forwarding endpoint of a device: an adb endpoint for Android or a
 * WebDriverAgent/devicekit endpoint for iOS.
 */
export interface DeviceConnectInfo {
    type: string;
    transport: string;
    endpoint: string;
}

export interface HarmonyWirelessTarget {
    address: string;
    connected: boolean;
}

export interface Rect {
    x: number;
    y: number;
    width: number;
    height: number;
}

export interface UINode {
    id: string;
    tagName: string;
    rect: Rect;
    props?: { [key: string]: any };
    children: UINode[];
}

export interface VersionCheckResult {
    current_version: string;
    latest_version: string;
    update_available: boolean;
}

export interface UpdateRelease {
    version: string;
    published_at?: string;
    release_url?: string;
    notes?: string;
}

export interface UpdateReleases {
    current: string;
    latest: string;
    updates: UpdateRelease[];
}

export interface UpdateInfo {
    current: string;
    latest: string;
    available: boolean;
    dev: boolean;
    release_url?: string;
    notes?: string;
    published_at?: string;
    asset?: string;
    asset_size?: number;
    download_url?: string;
    desktop: boolean;
}

export interface UpdateProgress {
    active: boolean;
    percent: number;
    error?: string;
}

export interface VersionInfo {
    version: string;
    git_commit: string;
    build_time: string;
}

export const PLUGIN_DISPLAY_LIST = ["card", "tab"] as const;
export type PluginDisplay = (typeof PLUGIN_DISPLAY_LIST)[number];

export interface PluginManifest {
    id?: string;
    name: string;
    version?: string;
    displayName?: string;
    description?: string;
    homepage?: string;
    height?: number;
    platforms?: string[];
    display?: PluginDisplay;
    allowed_hosts?: string[];
}

export type PluginSignatureStatus = "valid" | "invalid" | "unsigned" | "unknown_key";
export type PluginSource = "builtin" | "market" | "user";

export interface Plugin {
    id: string;
    src: string;
    manifest: PluginManifest;
    enabled: boolean;
    builtin?: boolean;
    signature?: PluginSignatureStatus;
    key_id?: string;
    source?: PluginSource;
}

export interface MYTHost {
    ip: string;
}

export interface MYTConfig {
    hosts: MYTHost[];
    auto_discover: boolean;
}

export const EMULATOR_PLATFORM_LIST = ["android", "ios", "vphone"] as const;
export type EmulatorPlatform = (typeof EMULATOR_PLATFORM_LIST)[number];

export const EMULATOR_CREATE_PLATFORM_LIST = ["android", "ios", "vphone"] as const;
export type EmulatorCreatePlatform = (typeof EMULATOR_CREATE_PLATFORM_LIST)[number];

export interface EmulatorBudget {
    capacity: number;
    usage: number;
}

export interface EmulatorAndroidBudgets {
    emu: EmulatorBudget;
}

export interface EmulatorIOSBudgets {
    sim: EmulatorBudget;
    vphone: EmulatorBudget;
}

export const EMULATOR_STATE_LIST = ["running", "stopped"] as const;
export type EmulatorState = (typeof EMULATOR_STATE_LIST)[number];

export interface Emulator {
    /** a-<AVD> for Android AVDs, i-<UDID> for iOS simulators. */
    id: string;
    name: string;
    platform: EmulatorPlatform;
    state: EmulatorState;
    running: boolean;
    /** Device profile (Android) or device type name (iOS). */
    device?: string;
    system_image?: string;
    runtime?: string;
    /** Device list ID while running, e.g. a-emulator-5554. */
    device_id?: string;
    /** Cluster slave that owns this emulator. */
    slave_id?: string;
    slave_name?: string;
    remote?: boolean;
    /** vphone VM configuration. */
    cpu_cores?: number;
    memory_mb?: number;
}

export interface EmulatorOption {
    identifier: string;
    name: string;
}

export interface EmulatorOptions {
    android_system_images: string[];
    ios_device_types: EmulatorOption[];
    ios_runtimes: EmulatorOption[];
}

export interface EmulatorNode {
    /** Empty for the local node. */
    slave_id?: string;
    name: string;
    android_ready: boolean;
    android_create_ready: boolean;
    ios_ready: boolean;
    options: EmulatorOptions;
    android: EmulatorAndroidBudgets;
    ios: EmulatorIOSBudgets;
}

export interface EmulatorList {
    emulators: Emulator[];
    android_ready: boolean;
    android_create_ready: boolean;
    ios_ready: boolean;
    options: EmulatorOptions;
    android: EmulatorAndroidBudgets;
    ios: EmulatorIOSBudgets;
    nodes: EmulatorNode[];
    android_error?: string;
    ios_error?: string;
    vphone_error?: string;
}

export interface EmulatorCreateRequest {
    platform: EmulatorCreatePlatform;
    name: string;
    /** Android device profile or iOS device type identifier. */
    device?: string;
    /** Android system-image package, e.g. system-images;android-34;google_apis;arm64-v8a. */
    system_image?: string;
    /** iOS runtime identifier. */
    runtime?: string;
    /** Create on this cluster slave instead of locally. */
    slave_id?: string;
}

export interface EmulatorPlatformLimits {
    android?: number | null;
    ios?: number | null;
    vphone?: number | null;
}

export interface EmulatorConfig {
    android_sdk: string;
    android_emulator: string;
    android_avdmanager: string;
    android_system_image: string;
    ios_simctl: string;
    vphone_cli: string;
    vphone_library_root: string;
    vphone_launchpad_cli: string;
    /** Per-platform capacity overrides; null/negative means dynamic, 0 disables creation. */
    max_emulators?: EmulatorPlatformLimits | null;
}

export interface EmulatorToolStatus {
    android_sdk: boolean;
    android_emulator: boolean;
    android_avdmanager: boolean;
    ios_simctl: boolean;
    ios_supported: boolean;
    vphone_cli: boolean;
    vphone_library_root: boolean;
    vphone_launchpad_cli: boolean;
    vphone_supported: boolean;
}

export interface EmulatorConfigView {
    /** Effective paths (saved values with auto-detected fallbacks). */
    android_sdk: string;
    android_emulator: string;
    android_avdmanager: string;
    android_system_image: string;
    ios_simctl: string;
    vphone_cli: string;
    vphone_library_root: string;
    vphone_launchpad_cli: string;
    max_emulators?: EmulatorPlatformLimits | null;
    /** Raw persisted values; empty fields mean auto-detect. */
    saved: EmulatorConfig;
    detected: EmulatorConfig;
    status: EmulatorToolStatus;
    android_system_images: string[];
}

export const FILE_TYPE_LIST = ["file", "directory"] as const;
export type DeviceFileType = (typeof FILE_TYPE_LIST)[number];

export interface DeviceFile {
    name: string;
    path: string;
    type: DeviceFileType;
    size: number;
}

export interface DeviceFileList {
    path: string;
    files: DeviceFile[];
}

export interface OpenAIConfig {
    base_url: string;
    api_key: string;
    /** Whether an API key is already persisted. The key is returned masked. */
    api_key_set?: boolean;
    model: string;
    /** Optional proxy URL (http/https/socks5/socks5h). Empty means direct connection. */
    proxy: string;
}

export interface JevConfig {
    /** Full decision endpoint URL, e.g. https://api.typesafe.ai/v1/systemone. */
    endpoint_url: string;
    api_key: string;
    /** Whether an API key is already persisted. The key is returned masked. */
    api_key_set?: boolean;
    model: string;
    /** Optional proxy URL (http/https/socks5/socks5h). Empty means direct connection. */
    proxy: string;
}

export interface PluginSummary {
    id: string;
    name: string;
    author: string;
    description: string;
    icon_url?: string;
    homepage?: string;
    repository?: string;
    license?: string;
    tags: string[];
    platforms: string[];
    latest_version: string;
    downloads: number;
    /** One-off price in points. 0 means free. */
    price_points?: number;
    updated_at: string;
    official?: boolean;
    key_id?: string;
    /** Whether the signed-in market account owns this plugin. */
    owned?: boolean;
}

export interface PluginVersion {
    version: string;
    sha256: string;
    size: number;
    price_points?: number;
    min_app_version?: string;
    changelog?: string;
    published_at: string;
    download_url: string;
}

export interface MarketItem extends PluginSummary {
    installed: boolean;
    installed_version?: string;
    update_available: boolean;
    owned: boolean;
}

export interface MarketList {
    source: string;
    total: number;
    page: number;
    page_size: number;
    /** Point balance of the signed-in market account, when logged in. */
    balance?: number;
    items: MarketItem[];
}

/** Signed-in plugin market account (the credential itself stays in the backend). */
export interface MarketAccount {
    logged_in: boolean;
    user_id?: number;
    login?: string;
    name?: string;
    avatar_url?: string;
    points: number;
    updated_at?: string;
}

export const MARKET_LOGIN_PHASE_LIST = [
    "idle",
    "pending",
    "approved",
    "expired",
    "error",
] as const;

export type MarketLoginPhase = (typeof MARKET_LOGIN_PHASE_LIST)[number];

/** Device login status returned while waiting for the browser approval. */
export interface MarketLoginStatus {
    status: MarketLoginPhase;
    user_code?: string;
    verification_uri?: string;
    verification_uri_complete?: string;
    expires_at?: string;
    interval?: number;
    error?: string;
    account?: MarketAccount;
}

export interface MarketSource {
    url: string;
    default_url: string;
    is_custom: boolean;
}

export interface DeviceEncoder {
    name: string;
    codec: string;
    type: "hw" | "sw" | "hybrid";
    vendor: boolean;
}

export interface DeviceEncoderList {
    video: DeviceEncoder[];
    audio: DeviceEncoder[];
}

export type ClusterSlaveMode = "push" | "direct";

export interface ClusterSlave {
    id: string;
    name: string;
    mode: ClusterSlaveMode;
    url?: string;
    ip?: string;
    username?: string;
    has_token: boolean;
    insecure_tls?: boolean;
    online: boolean;
    disabled: boolean;
    include_nested: boolean;
    node_id?: string;
    last_seen: string;
    version?: string;
    device_count: number;
    created_at: string;
}

export interface ClusterSlaveDirectConfig {
    url: string;
    token?: string;
    username?: string;
    password?: string;
    insecure_tls?: boolean;
}

export interface ClusterSlaveCreate {
    name: string;
    mode?: ClusterSlaveMode;
    direct?: ClusterSlaveDirectConfig;
    include_nested?: boolean;
}

export interface ClusterSlaveUpdate {
    name?: string;
    disabled?: boolean;
    direct?: Partial<ClusterSlaveDirectConfig>;
    include_nested?: boolean;
}

export interface ClusterSlaveTokenResult {
    slave: ClusterSlave;
    token?: string;
}

export const APP_SCOPE_LIST = ["user", "system", "all"] as const;
export type AppScope = (typeof APP_SCOPE_LIST)[number];

// Installable package extension per device platform. The backend validates the
// same mapping, so a new platform must be added in both places.
export const APP_PACKAGE_EXTENSION = {
    android: ".apk",
    ios: ".ipa",
    harmony: ".hap",
    myt: ".apk",
} as const;
export type AppPackagePlatform = keyof typeof APP_PACKAGE_EXTENSION;

export function appPackageExtension(platform: string): string {
    return APP_PACKAGE_EXTENSION[platform as AppPackagePlatform] ?? "";
}

// Task lifecycle states. The Go side mirrors these in webserver.TaskStatus;
// keep both lists in sync.
export const TASK_STATUS_LIST = ["queued", "running", "succeeded", "failed"] as const;
export type TaskStatus = (typeof TASK_STATUS_LIST)[number];

// Task stages refine a running task with the phase its implementation reached.
// The Go side mirrors these in webserver.TaskStage.
export const TASK_STAGE_LIST = ["downloading", "installing", "finalizing"] as const;
export type TaskStage = (typeof TASK_STAGE_LIST)[number];

export interface TaskProgress {
  percent: number;
  stage?: TaskStage;
}

export interface TaskInput {
  file_name?: string;
  url?: string;
}

// Task is one asynchronous operation tracked by the server.
export interface Task {
  id: string;
  type: string;
  device_id: string;
  status: TaskStatus;
  progress: TaskProgress;
  input: TaskInput;
  error?: string;
  created_at: string;
  started_at?: string;
  finished_at?: string;
}

export interface TaskList {
  tasks: Task[];
}

export interface DeviceAppList {
    apps: string[];
}

export interface CurrentApp {
    app_id: string;
    activity?: string;
}

export const CLIPBOARD_KIND_LIST = ["text", "image"] as const;

export type ClipboardKind = (typeof CLIPBOARD_KIND_LIST)[number];

export interface DeviceClipboardImage {
    mime: string;
    /** Standard base64, without a data URL prefix. */
    data: string;
}

export interface DeviceClipboard {
    kind: ClipboardKind;
    text?: string;
    image?: DeviceClipboardImage;
}

export interface DeviceLocation {
    latitude: number;
    longitude: number;
    altitude?: number;
}

export interface DeviceSettingsState {
    language: string;
}

export const AUDIENCE_LIST = ["desktop", "server"] as const;
export type Audience = (typeof AUDIENCE_LIST)[number];

export type ServerConfig = {
    disable_device_listing?: boolean;
    version: string;
    git_commit: string;
    build_time: string;
    audience?: Audience;
}

// --- Identity and presence ---

export const AUTH_SOURCE_LIST = ["proxy", "login", "mcp", "token", "anonymous"] as const;
export type AuthSource = (typeof AUTH_SOURCE_LIST)[number];

export const API_TOKEN_ROLES = ["admin", "user", "observer"] as const;
export type ApiTokenRole = (typeof API_TOKEN_ROLES)[number];

export interface ApiToken {
    id: string;
    name: string;
    role: ApiTokenRole;
    token: string;
}

export interface UserRecord {
    id: string;
    name: string;
    email?: string;
    avatar_url?: string;
    role: ApiTokenRole;
    token: string;
    created_at?: string;
    updated_at?: string;
}

export const TAKEOVER_POLICY_LIST = ["none", "admin", "all"] as const;
export type TakeoverPolicy = (typeof TAKEOVER_POLICY_LIST)[number];

export const DEVICE_ACCESS_MODE_LIST = ["control", "readonly"] as const;
export type DeviceAccessMode = (typeof DEVICE_ACCESS_MODE_LIST)[number];

export const IDLE_TIMEOUT_LIST = ["1m", "5m", "10m", "30m", "1h"] as const;
export type IdleTimeout = (typeof IDLE_TIMEOUT_LIST)[number];

export const OCCUPANCY_STATE_LIST = ["free", "mine", "shared", "readonly", "busy", "preempted"] as const;
export type OccupancyState = (typeof OCCUPANCY_STATE_LIST)[number];

export interface Me {
    id: string;
    name: string;
    /** Display name chosen by an anonymous browser; empty until one is set. */
    nickname?: string;
    email: string;
    anonymous: boolean;
    auth_source: AuthSource;
    avatar_url: string;
    signout_url: string;
    presence_enabled: boolean;
    auth_required: boolean;
    token?: string;
    role?: ApiTokenRole;
}

export interface Occupant {
    id: string;
    name: string;
    nickname?: string;
    email?: string;
    avatar_url?: string;
    anonymous: boolean;
    sessions: number;
    last_seen: string;
}

export interface PresenceNotice {
    reason: string;
    by: Occupant;
    at: string;
}

export interface Occupancy {
    device_id: string;
    state: OccupancyState;
    in_use: boolean;
    mine: boolean;
    since?: string;
    occupants?: Occupant[];
    observers?: Occupant[];
    takeover: TakeoverPolicy;
    can_takeover: boolean;
    can_observe: boolean;
    notice?: PresenceNotice;
    /** Caller's device session ID on this device (s-...); present when the caller has a session. */
    session_id?: string;
    /** Caller's session mode on this device. */
    mode?: DeviceAccessMode;
    /** Deadline of the caller's own session: max(ttl lease, last_seen + idle_timeout). */
    expires_at?: string;
    /** Set when the caller views the device through somebody else's shared session link. */
    shared?: boolean;
    /** Identities currently watching this session through a shared link (owner view). */
    shared_viewers?: Occupant[];
}

export interface AccessAuthConfig {
    trusted_proxies: string[];
    require_identity: boolean;
    signout_url: string;
}

export interface AccessPresenceConfig {
    enabled: boolean;
    takeover: TakeoverPolicy;
    idle_timeout: IdleTimeout;
    allow_observers: boolean;
}

export interface AccessConfig {
    auth: AccessAuthConfig;
    presence: AccessPresenceConfig;
}

export interface AccessConfigResponse {
    config: AccessConfig;
    config_file: string;
}
