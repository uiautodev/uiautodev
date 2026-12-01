export interface DeviceMeta {
    remark?: string;
    wda_port?: number;
    wda_mjpeg_port?: number;
    wda_bundle_id?: string;
}

export interface APIDevice {
    platform: string;
    id: string;
    props: {
        serial: string;
        model?: string;
        product?: string;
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

export interface PluginManifest {
    id?: string;
    name: string;
    version?: string;
    displayName?: string;
    description?: string;
    homepage?: string;
    height?: number;
    platforms?: string[];
    display?: string;
    allowed_hosts?: string[];
}

export interface Plugin {
    id: string;
    src: string;
    manifest: PluginManifest;
    enabled: boolean;
    builtin?: boolean;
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
    updated_at: string;
}

export interface PluginVersion {
    version: string;
    sha256: string;
    size: number;
    min_app_version?: string;
    changelog?: string;
    published_at: string;
    download_url: string;
}

export interface MarketItem extends PluginSummary {
    installed: boolean;
    installed_version?: string;
    update_available: boolean;
}

export interface MarketList {
    source: string;
    total: number;
    page: number;
    page_size: number;
    items: MarketItem[];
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
    username?: string;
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
    username: string;
    password: string;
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
} as const;
export type AppPackagePlatform = keyof typeof APP_PACKAGE_EXTENSION;

export function appPackageExtension(platform: string): string {
    return APP_PACKAGE_EXTENSION[platform as AppPackagePlatform] ?? "";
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

export const AUTH_SOURCE_LIST = ["proxy", "login", "mcp", "anonymous"] as const;
export type AuthSource = (typeof AUTH_SOURCE_LIST)[number];

export const CONFLICT_POLICY_LIST = ["preempt", "exclusive"] as const;
export type ConflictPolicy = (typeof CONFLICT_POLICY_LIST)[number];

export const DEVICE_ACCESS_MODE_LIST = ["control", "readonly"] as const;
export type DeviceAccessMode = (typeof DEVICE_ACCESS_MODE_LIST)[number];

export const IDLE_TIMEOUT_LIST = ["1m", "5m", "10m", "30m", "1h"] as const;
export type IdleTimeout = (typeof IDLE_TIMEOUT_LIST)[number];

export const OCCUPANCY_STATE_LIST = ["free", "mine", "shared", "readonly", "busy", "preempted"] as const;
export type OccupancyState = (typeof OCCUPANCY_STATE_LIST)[number];

export interface Me {
    id: string;
    name: string;
    email: string;
    anonymous: boolean;
    auth_source: AuthSource;
    avatar_url: string;
    signout_url: string;
    presence_enabled: boolean;
    auth_required: boolean;
}

export interface Occupant {
    id: string;
    name: string;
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
    policy: ConflictPolicy;
    can_takeover: boolean;
    can_observe: boolean;
    notice?: PresenceNotice;
}

export interface AccessAuthConfig {
    trusted_proxies: string[];
    require_identity: boolean;
    signout_url: string;
}

export interface AccessPresenceConfig {
    enabled: boolean;
    conflict_policy: ConflictPolicy;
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

// --- API documentation ---

export const DOC_TAG_LIST = [
    "system",
    "access",
    "devices",
    "apps",
    "ui",
    "stream",
    "plugins",
    "market",
    "openai",
    "jev",
    "mcp",
    "cluster",
    "proxy",
] as const;
export type DocTag = (typeof DOC_TAG_LIST)[number];

export const DOC_AUTH_LIST = ["public", "session", "management", "mcp", "desktop_token", "slave_token"] as const;
export type DocAuth = (typeof DOC_AUTH_LIST)[number];

export const DOC_TRANSPORT_LIST = ["http", "websocket", "stream"] as const;
export type DocTransport = (typeof DOC_TRANSPORT_LIST)[number];

export const DOC_PARAM_LOCATION_LIST = ["path", "query", "header"] as const;
export type DocParamLocation = (typeof DOC_PARAM_LOCATION_LIST)[number];

export const DOC_VALUE_TYPE_LIST = ["string", "integer", "number", "boolean", "object", "array"] as const;
export type DocValueType = (typeof DOC_VALUE_TYPE_LIST)[number];

export interface APIDocParam {
    name: string;
    in: DocParamLocation;
    type: DocValueType;
    required: boolean;
    description?: string;
    default?: unknown;
    enum?: string[];
    example?: unknown;
}

export interface APIDocField {
    name: string;
    type: DocValueType;
    required: boolean;
    description?: string;
    enum?: string[];
}

export interface APIDocBody {
    content_type: string;
    description?: string;
    fields?: APIDocField[];
    example?: unknown;
}

export interface APIDocResponse {
    status: number;
    description?: string;
    example?: unknown;
}

export interface APIDocEndpoint {
    method: string;
    path: string;
    tag: DocTag;
    summary: string;
    description?: string;
    auth: DocAuth;
    transport: DocTransport;
    params?: APIDocParam[];
    body?: APIDocBody;
    responses?: APIDocResponse[];
    deprecated?: boolean;
}

export interface APIDocTag {
    key: DocTag;
    description: string;
}

export interface APIDocCatalog {
    version: string;
    generated_at: string;
    tags: APIDocTag[];
    endpoints: APIDocEndpoint[];
}
