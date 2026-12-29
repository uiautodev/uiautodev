import axios from "axios";
import { isWailsEnv } from "$lib/wails-env";
import { deviceSessions } from "$lib/stores/device-sessions";
import { appPackageExtension } from "./schemas";
import type {
  APIDevice,
  UINode,
  ServerConfig,
  Plugin,
  PluginDisplay,
  OpenAIConfig,
  JevConfig,
  MYTConfig,
  DeviceFileList,
  MarketList,
  MarketSource,
  MarketAccount,
  MarketLoginStatus,
  DeviceMeta,
  DeviceConnectInfo,
  HarmonyWirelessTarget,
  DeviceEncoderList,
  DeviceAppList,
  Task,
  TaskList,
  CurrentApp,
  DeviceClipboard,
  DeviceLocation,
  DeviceSettingsState,
  AppScope,
  VersionCheckResult,
  ClusterSlave,
  ClusterSlaveCreate,
  ClusterSlaveTokenResult,
  ClusterSlaveUpdate,
  UpdateInfo,
  UpdateProgress,
  UpdateReleases,
  Me,
  Occupancy,
  DeviceAccessMode,
  AccessConfig,
  AccessConfigResponse,
  ApiToken,
  ApiTokenRole,
  UserRecord,
  Emulator,
  EmulatorConfig,
  EmulatorConfigView,
  EmulatorCreateRequest,
  EmulatorList,
} from "./schemas";
import type { OpenAPIDocument } from "./openapi";

export const DUMP_BACKENDS = ["a11y", "yadb", "uiautomator"] as const;
export type DumpBackend = (typeof DUMP_BACKENDS)[number];

/**
 * Fetch UI tree (main screen) for a device by id.
 * `backend` selects the Android dump method; omit it to use the server default
 * (persistent accessibility dump, then yadb, then uiautomator).
 * Returns a `UINode` or `null` according to the API spec.
 */
export async function getUiTree(deviceId: string, backend?: DumpBackend): Promise<UINode | null> {
  const res = await api.get<UINode | null>(`/api/v1/devices/${deviceId}/uitree`, {
    params: backend ? { backend } : {},
  });
  return res.data;
}

/**
 * Subscribe to device list changes over a WebSocket. The backend re-reads the
 * list and only pushes when it changed, so callers no longer need to poll.
 * Returns an unsubscribe function.
 */
export function subscribeDeviceList(
  platform: string,
  handlers: {
    onDevices: (devices: APIDevice[]) => void;
    onError?: (message: string) => void;
  },
): () => void {
  let stopped = false;
  let socket: WebSocket | null = null;
  let retryTimer: ReturnType<typeof setTimeout> | null = null;
  let retries = 0;

  const scheduleReconnect = () => {
    if (stopped) return;
    const delay = Math.min(1000 * 2 ** retries++, 10000);
    retryTimer = setTimeout(connect, delay);
  };

  const connect = () => {
    if (stopped) return;
    socket = new WebSocket(`${baseWSURL}/stream/devices?platform=${encodeURIComponent(platform)}`);
    socket.onopen = () => {
      retries = 0;
    };
    socket.onmessage = (event) => {
      try {
        const message = JSON.parse(event.data as string) as { devices?: APIDevice[]; error?: string };
        if (message.error) {
          handlers.onError?.(message.error);
          return;
        }
        handlers.onDevices(message.devices ?? []);
      } catch (error) {
        console.error("invalid device list message", error);
      }
    };
    socket.onclose = () => {
      socket = null;
      scheduleReconnect();
    };
    socket.onerror = () => {
      socket?.close();
    };
  };

  connect();
  return () => {
    stopped = true;
    if (retryTimer) clearTimeout(retryTimer);
    socket?.close();
  };
}

/** Terminal control frames exchanged as JSON text frames; binary frames are PTY data. */
export type TerminalMessageType = "resize" | "exit" | "error";

export interface TerminalMessage {
  type: TerminalMessageType;
  rows?: number;
  cols?: number;
  code?: number;
  message?: string;
}

/** Appends the device's active session_id to a WebSocket or URL query. */
export function rewriteDeviceStreamURL(url: string, deviceId: string, reactiveSessionId?: string): string {
  const sessionId = reactiveSessionId ?? deviceSessions.forDevice(deviceId)?.sessionId;
  if (!sessionId) return url;
  const encoded = `/${encodeURIComponent(sessionId)}/`;
  return url.replace(/\/stream\/devices\/[^/]+\//, `/stream/devices${encoded}`);
}

/** WebSocket URL of the interactive terminal session for a local device. */
export function getTerminalURL(deviceId: string, rows: number, cols: number): string {
  const params = new URLSearchParams({ rows: String(rows), cols: String(cols) });
  const url = `${baseWSURL}/stream/devices/${encodeURIComponent(deviceId)}/terminal?${params.toString()}`;
  return rewriteDeviceStreamURL(url, deviceId);
}

/** Tell the remote PTY about a new window size. */
export function sendTerminalResize(socket: WebSocket, rows: number, cols: number): void {
  if (socket.readyState !== WebSocket.OPEN) return;
  const message: TerminalMessage = { type: "resize", rows, cols };
  socket.send(JSON.stringify(message));
}

export async function getScreenshot(deviceId: string): Promise<Blob> {
  const res = await api.get<string>(`/api/v1/devices/${deviceId}/screenshot`);
  const base64Data = res.data;
  const binaryString = atob(base64Data);
  const bytes = new Uint8Array(binaryString.length);
  for (let i = 0; i < binaryString.length; i++) {
    bytes[i] = binaryString.charCodeAt(i);
  }
  return new Blob([bytes], { type: "image/png" });
}

/**
 * Query UI tree using XPath and return matching nodes.
 */
export async function queryXPath(tree: UINode, xpath: string): Promise<UINode[]> {
  const res = await api.post<UINode[]>("/api/v1/ui/xpath-query", { uitree: tree, xpath });
  return res.data;
}

/**
 * Convert a UI tree to uiautomator-style XML.
 */
export async function treeToXML(tree: UINode): Promise<string> {
  const res = await api.post<string>("/api/v1/ui/xml", { uitree: tree });
  return res.data;
}

export async function getDeviceInfo(deviceId: string, signal?: AbortSignal): Promise<APIDevice> {
  const res = await api.get<APIDevice>(`/api/v1/devices/${deviceId}`, { signal });
  return res.data;
}

/** Forwarding endpoint of a device; Android returns an adb endpoint. */
export async function getDeviceConnect(deviceId: string): Promise<DeviceConnectInfo> {
  const res = await api.get<DeviceConnectInfo>(`/api/v1/devices/${encodeURIComponent(deviceId)}/connect`);
  return res.data;
}

/** Saved HarmonyOS wireless debugging targets and their connection state. */
export async function listHarmonyWirelessTargets(): Promise<HarmonyWirelessTarget[]> {
  const res = await api.get<{ targets: HarmonyWirelessTarget[] }>("/api/v1/harmony/wireless");
  return res.data?.targets ?? [];
}

/** Connect a HarmonyOS device over the network with hdc tconn. */
export async function connectHarmonyWireless(address: string): Promise<HarmonyWirelessTarget> {
  const res = await api.post<HarmonyWirelessTarget>("/api/v1/harmony/wireless", { address });
  return res.data;
}

/** Disconnect and forget a saved HarmonyOS wireless target. */
export async function disconnectHarmonyWireless(address: string): Promise<void> {
  await api.delete(`/api/v1/harmony/wireless/${encodeURIComponent(address)}`);
}

export async function setDeviceMeta(deviceId: string, meta: DeviceMeta): Promise<DeviceMeta> {
  const res = await api.put<DeviceMeta>(`/api/v1/devices/${deviceId}/meta`, meta);
  return res.data;
}

export async function deleteDeviceMeta(deviceId: string): Promise<void> {
  await api.delete(`/api/v1/devices/${deviceId}/meta`);
}

/**
 * Press a key on the device. metaState is a bitmask of modifier keys
 * (AndroidKeyEventMeta), used for combination key events on HarmonyOS.
 */
export async function pressKey(deviceId: string, key: string, metaState = 0): Promise<void> {
  await api.post(`/api/v1/devices/${deviceId}/actions/press-key`, { key, metaState });
}

export async function inputText(deviceId: string, text: string): Promise<void> {
  await api.post(`/api/v1/devices/${deviceId}/actions/input-text`, { text });
}

export async function clearText(deviceId: string): Promise<void> {
  await api.post(`/api/v1/devices/${deviceId}/actions/clear-text`);
}

/** Read the device clipboard; text or an image according to `kind`. */
export async function getClipboard(deviceId: string): Promise<DeviceClipboard> {
  const res = await api.get<DeviceClipboard>(`/api/v1/devices/${encodeURIComponent(deviceId)}/clipboard`);
  return res.data;
}

/** Replace the device clipboard with text or an image. */
export async function setClipboard(deviceId: string, content: DeviceClipboard): Promise<void> {
  await api.put(`/api/v1/devices/${encodeURIComponent(deviceId)}/clipboard`, content);
}

/** Set the simulated location of the device. */
export async function setDeviceLocation(deviceId: string, location: DeviceLocation): Promise<void> {
  await api.put(`/api/v1/devices/${encodeURIComponent(deviceId)}/location`, location);
}

/** Clear the simulated location of the device. */
export async function clearDeviceLocation(deviceId: string): Promise<void> {
  await api.delete(`/api/v1/devices/${encodeURIComponent(deviceId)}/location`);
}

/** Read the device's current system language. */
export async function getDeviceLanguage(deviceId: string): Promise<string> {
  const res = await api.get<DeviceSettingsState>(
    `/api/v1/devices/${encodeURIComponent(deviceId)}/settings`,
  );
  return res.data.language ?? "";
}

/** Set the device's system language. */
export async function setDeviceLanguage(deviceId: string, language: string): Promise<void> {
  await api.patch(`/api/v1/devices/${encodeURIComponent(deviceId)}/settings`, { language });
}

/**
 * A tap position in the streamed video coordinate space, matching
 * screenWidth/screenHeight (device resolution, or cropped dimensions).
 */
export interface TapPoint {
  x: number;
  y: number;
  screenWidth: number;
  screenHeight: number;
}

export async function tapDevice(deviceId: string, point: TapPoint): Promise<void> {
  await api.post(`/api/v1/devices/${deviceId}/actions/tap`, point);
}

export interface WindowSize {
  width: number;
  height: number;
}

export async function getWindowSize(deviceId: string): Promise<WindowSize> {
  const res = await api.get<WindowSize>(`/api/v1/devices/${deviceId}/window/size`);
  return res.data;
}

export async function getDeviceEncoders(deviceId: string): Promise<DeviceEncoderList> {
  const res = await api.get<DeviceEncoderList>(`/api/v1/devices/${deviceId}/encoders`);
  return res.data;
}

function deviceAppPath(deviceId: string, appId: string): string {
  return `/api/v1/devices/${encodeURIComponent(deviceId)}/apps/${encodeURIComponent(appId)}`;
}

export async function listDeviceApps(deviceId: string, scope: AppScope = "user"): Promise<string[]> {
  const res = await api.get<DeviceAppList>(`/api/v1/devices/${encodeURIComponent(deviceId)}/apps`, {
    params: { scope },
  });
  return res.data.apps ?? [];
}

export async function getCurrentDeviceApp(deviceId: string): Promise<CurrentApp> {
  const res = await api.get<CurrentApp>(`/api/v1/devices/${encodeURIComponent(deviceId)}/apps/current`);
  return res.data;
}

export async function startDeviceApp(deviceId: string, appId: string, activity?: string): Promise<CurrentApp> {
  const res = await api.post<CurrentApp>(`${deviceAppPath(deviceId, appId)}/start`, {
    activity: activity ?? "",
  });
  return res.data;
}

export async function stopDeviceApp(deviceId: string, appId: string): Promise<void> {
  await api.post(`${deviceAppPath(deviceId, appId)}/stop`);
}

export async function uninstallDeviceApp(deviceId: string, appId: string): Promise<void> {
  await api.delete(deviceAppPath(deviceId, appId));
}

export async function installDeviceApp(
  deviceId: string,
  file: File,
  onUploadProgress?: (percent: number) => void,
): Promise<Task> {
  const form = new FormData();
  form.append("file", file);
  const res = await api.post<Task>(`/api/v1/devices/${encodeURIComponent(deviceId)}/apps`, form, {
    onUploadProgress: (event) => {
      if (!onUploadProgress || !event.total) return;
      const percent = Math.min(100, Math.round((event.loaded / event.total) * 100));
      onUploadProgress(percent);
    },
  });
  return res.data;
}

/** Returns one asynchronous task. */
export async function getTask(taskId: string): Promise<Task> {
  const res = await api.get<Task>(`/api/v1/tasks/${encodeURIComponent(taskId)}`);
  return res.data;
}

/** Downloads a package from a URL and queues its installation. */
export async function installDeviceAppFromURL(deviceId: string, url: string): Promise<Task> {
  const res = await api.post<Task>(`/api/v1/devices/${encodeURIComponent(deviceId)}/apps`, { url });
  return res.data;
}

/** Lists the asynchronous tasks for a device, newest first. */
export async function getDeviceTasks(deviceId: string): Promise<Task[]> {
  const res = await api.get<TaskList>(`/api/v1/devices/${encodeURIComponent(deviceId)}/tasks`);
  return res.data.tasks;
}

export async function getServerConfig(): Promise<ServerConfig> {
  const response = await api.get<ServerConfig>("/api/v1/server/config");
  return response.data;
}

export async function getLatestVersion(signal?: AbortSignal): Promise<VersionCheckResult> {
  const response = await api.get<VersionCheckResult>("/api/v1/version/latest", { signal });
  return response.data;
}

export async function getUpdateInfo(signal?: AbortSignal): Promise<UpdateInfo> {
  const response = await api.get<UpdateInfo>("/api/v1/update", { signal });
  return response.data;
}

export async function getUpdateReleases(signal?: AbortSignal): Promise<UpdateReleases> {
  const response = await api.get<UpdateReleases>("/api/v1/update/releases", { signal });
  return response.data;
}

export async function startUpdate(): Promise<void> {
  await api.post("/api/v1/update");
}

/** Asks the standalone server to exit so its supervisor can restart it. */
export async function quitServer(token: string): Promise<void> {
  await api.post("/api/v1/server/quit", {}, { headers: { Authorization: `Bearer ${token}` } });
}

export async function getUpdateProgress(): Promise<UpdateProgress> {
  const response = await api.get<UpdateProgress>("/api/v1/update/status");
  return response.data;
}

export async function setLocalePreference(locale: string): Promise<void> {
  await api.put("/api/v1/settings/locale", { locale });
}

// --- Management auth ---

export interface ManagementAuthStatus {
  initialized: boolean;
  suggested_password?: string;
  auth_required?: boolean;
  config_file?: string;
  plugin_dir?: string;
}

export async function getManagementAuthStatus(): Promise<ManagementAuthStatus> {
  const res = await api.get<ManagementAuthStatus>("/api/v1/plugins/auth");
  return res.data;
}

export async function setupManagementAuth(password: string): Promise<string> {
  const res = await api.post<{ token: string }>("/api/v1/plugins/auth/setup", { password });
  return res.data.token;
}

export async function loginManagementAuth(password: string): Promise<string> {
  const res = await api.post<{ token: string }>("/api/v1/plugins/auth", { password });
  return res.data.token;
}

export async function listPlugins(enabled?: "all" | "enabled"): Promise<Plugin[]> {
  const res = await api.get<Plugin[]>("/api/v1/plugins", {
    params: enabled ? { enabled } : {},
  });
  return res.data ?? [];
}

export async function setPluginEnabled(token: string, id: string, enabled: boolean): Promise<void> {
  await api.put(
    `/api/v1/plugins/${id}`,
    { enabled },
    {
      headers: { Authorization: `Bearer ${token}` },
    },
  );
}

export async function setPluginDisplay(token: string, id: string, display: PluginDisplay): Promise<void> {
  await api.put(
    `/api/v1/plugins/${id}`,
    { display },
    {
      headers: { Authorization: `Bearer ${token}` },
    },
  );
}

export async function installPlugin(token: string, file: File): Promise<void> {
  const formData = new FormData();
  formData.append("file", file);
  await api.post("/api/v1/plugins", formData, {
    headers: { Authorization: `Bearer ${token}` },
  });
}

export async function uninstallPlugin(token: string, id: string): Promise<void> {
  await api.delete(`/api/v1/plugins/${id}`, {
    headers: { Authorization: `Bearer ${token}` },
  });
}

// --- Plugin market ---

export interface MarketQuery {
  q?: string;
  tag?: string;
  platform?: string;
  page?: number;
  page_size?: number;
}

export async function listMarketPlugins(token: string, params: MarketQuery = {}): Promise<MarketList> {
  const res = await api.get<MarketList>("/api/v1/market/plugins", {
    params,
    headers: { Authorization: `Bearer ${token}` },
  });
  return res.data;
}

export async function installMarketPlugin(token: string, id: string, version?: string): Promise<void> {
  await api.post(`/api/v1/market/plugins/${id}/install`, version ? { version } : {}, {
    headers: { Authorization: `Bearer ${token}` },
  });
}

export async function getMarketSource(token: string): Promise<MarketSource> {
  const res = await api.get<MarketSource>("/api/v1/settings/market", {
    headers: { Authorization: `Bearer ${token}` },
  });
  return res.data;
}

// --- Plugin market account ---

/** Start a device login. The caller opens `verification_uri_complete`. */
export async function startMarketLogin(token: string): Promise<MarketLoginStatus> {
  const res = await api.post<MarketLoginStatus>(
    "/api/v1/account/login",
    {},
    { headers: { Authorization: `Bearer ${token}` } }
  );
  return res.data;
}

/** Poll the in-flight device login. */
export async function getMarketLoginStatus(token: string): Promise<MarketLoginStatus> {
  const res = await api.get<MarketLoginStatus>("/api/v1/account/login", {
    headers: { Authorization: `Bearer ${token}` },
  });
  return res.data;
}

/** Abandon the in-flight device login. */
export async function cancelMarketLogin(token: string): Promise<MarketLoginStatus> {
  const res = await api.delete<MarketLoginStatus>("/api/v1/account/login", {
    headers: { Authorization: `Bearer ${token}` },
  });
  return res.data;
}

/** Read the signed-in market account. `refresh` re-reads profile and points. */
export async function getMarketAccount(
  token: string,
  refresh = false
): Promise<MarketAccount> {
  const res = await api.get<MarketAccount>("/api/v1/account", {
    params: refresh ? { refresh: 1 } : {},
    headers: { Authorization: `Bearer ${token}` },
  });
  return res.data;
}

/** Sign out of the market (revokes this device's credential). */
export async function logoutMarketAccount(token: string): Promise<MarketAccount> {
  const res = await api.post<MarketAccount>(
    "/api/v1/account/logout",
    {},
    { headers: { Authorization: `Bearer ${token}` } }
  );
  return res.data;
}

// --- Cluster ---

export async function listClusterSlaves(token: string): Promise<ClusterSlave[]> {
  const res = await api.get<ClusterSlave[]>("/api/v1/cluster/slaves", {
    headers: { Authorization: `Bearer ${token}` },
  });
  return res.data ?? [];
}

export async function createClusterSlave(token: string, input: ClusterSlaveCreate): Promise<ClusterSlaveTokenResult> {
  const res = await api.post<ClusterSlaveTokenResult>("/api/v1/cluster/slaves", input, {
    headers: { Authorization: `Bearer ${token}` },
  });
  return res.data;
}

export async function updateClusterSlave(
  token: string,
  id: string,
  updates: ClusterSlaveUpdate,
): Promise<ClusterSlave> {
  const res = await api.patch<ClusterSlave>(`/api/v1/cluster/slaves/${id}`, updates, {
    headers: { Authorization: `Bearer ${token}` },
  });
  return res.data;
}

export async function deleteClusterSlave(token: string, id: string): Promise<void> {
  await api.delete(`/api/v1/cluster/slaves/${id}`, {
    headers: { Authorization: `Bearer ${token}` },
  });
}

export async function rotateClusterSlaveToken(token: string, id: string): Promise<ClusterSlaveTokenResult> {
  const res = await api.put<ClusterSlaveTokenResult>(
    `/api/v1/cluster/slaves/${id}/token`,
    {},
    { headers: { Authorization: `Bearer ${token}` } },
  );
  return res.data;
}

export async function upgradeClusterSlave(token: string, id: string): Promise<void> {
  await api.post(
    `/api/v1/cluster/slaves/${id}/upgrade`,
    {},
    { headers: { Authorization: `Bearer ${token}` } },
  );
}

// --- API tokens ---

export async function listTokens(token: string): Promise<ApiToken[]> {
  const res = await api.get<ApiToken[]>("/api/v1/tokens", {
    headers: { Authorization: `Bearer ${token}` },
  });
  return res.data ?? [];
}

export async function createToken(token: string, input: { name: string; role: ApiTokenRole }): Promise<ApiToken> {
  const res = await api.post<ApiToken>("/api/v1/tokens", input, {
    headers: { Authorization: `Bearer ${token}` },
  });
  return res.data;
}

export async function deleteToken(token: string, id: string): Promise<void> {
  await api.delete(`/api/v1/tokens/${id}`, {
    headers: { Authorization: `Bearer ${token}` },
  });
}

export async function updateTokenRole(token: string, id: string, role: ApiTokenRole): Promise<ApiToken> {
  const res = await api.patch<ApiToken>(`/api/v1/tokens/${id}`, { role }, {
    headers: { Authorization: `Bearer ${token}` },
  });
  return res.data;
}

export async function resetToken(token: string, id: string): Promise<ApiToken> {
  const res = await api.put<ApiToken>(`/api/v1/tokens/${id}/token`, {}, {
    headers: { Authorization: `Bearer ${token}` },
  });
  return res.data;
}

// --- User tokens ---
export async function listUsers(token: string, query = ""): Promise<UserRecord[]> {
  const res = await api.get<UserRecord[]>("/api/v1/users", {
    headers: { Authorization: `Bearer ${token}` },
    params: query ? { q: query } : undefined,
  });
  return res.data;
}

export async function updateUserRole(token: string, id: string, role: ApiTokenRole): Promise<UserRecord> {
  const res = await api.patch<UserRecord>(`/api/v1/users/${encodeURIComponent(id)}`, { role }, {
    headers: { Authorization: `Bearer ${token}` },
  });
  return res.data;
}

export async function resetUserToken(token: string, id: string): Promise<UserRecord> {
  const res = await api.put<UserRecord>(`/api/v1/users/${encodeURIComponent(id)}/token`, {}, {
    headers: { Authorization: `Bearer ${token}` },
  });
  return res.data;
}

// --- OpenAI provider config ---
export async function getOpenAIConfig(token: string): Promise<OpenAIConfig> {
  const res = await api.get<OpenAIConfig>("/api/v1/settings/openai", {
    headers: { Authorization: `Bearer ${token}` },
  });
  return res.data;
}

export async function setOpenAIConfig(token: string, config: OpenAIConfig): Promise<OpenAIConfig> {
  const res = await api.put<OpenAIConfig>("/api/v1/settings/openai", config, {
    headers: { Authorization: `Bearer ${token}` },
  });
  return res.data;
}

export async function getOpenAIModels(token: string, baseURL: string, apiKey: string, proxy = ""): Promise<string[]> {
  const res = await api.post<string[]>(
    "/api/v1/openai/models",
    { base_url: baseURL, api_key: apiKey, proxy },
    {
      headers: { Authorization: `Bearer ${token}` },
    },
  );
  return res.data;
}

/**
 * Proxy an OpenAI chat completion through the configured provider so plugins
 * can call it without the api_key. Uses a raw fetch (not the `api` client so the
 * OpenAI-shaped response is returned as-is); streaming is handled by the
 * dedicated SSE endpoint in PluginIframe.
 */
export async function postOpenAICompletion(params: Record<string, any>): Promise<any> {
  const res = await fetch(`${baseURL}/api/v1/openai/chat/completions`, {
    method: "POST",
    headers: { "Content-Type": "application/json", Accept: "application/json" },
    body: JSON.stringify(params),
  });
  if (!res.ok) {
    const text = await res.text();
    throw new Error(`openai request failed (HTTP ${res.status}): ${text}`);
  }
  return res.json();
}

// --- Jev provider config ---
export async function getJevConfig(token: string): Promise<JevConfig> {
  const res = await api.get<JevConfig>("/api/v1/settings/jev", {
    headers: { Authorization: `Bearer ${token}` },
  });
  return res.data;
}

export async function setJevConfig(token: string, config: JevConfig): Promise<JevConfig> {
  const res = await api.put<JevConfig>("/api/v1/settings/jev", config, {
    headers: { Authorization: `Bearer ${token}` },
  });
  return res.data;
}

/**
 * Proxy a Jev decision through the configured endpoint so plugins can call it
 * without the api_key. Returns the raw Jev response ({id, model, answers, ...}).
 */
export async function postJevDecision(params: Record<string, any>): Promise<any> {
  const res = await fetch(`${baseURL}/api/v1/jev/decisions`, {
    method: "POST",
    headers: { "Content-Type": "application/json", Accept: "application/json" },
    body: JSON.stringify(params),
  });
  if (!res.ok) {
    const text = await res.text();
    throw new Error(`jev request failed (HTTP ${res.status}): ${text}`);
  }
  return res.json();
}

// --- Identity and presence ---

export async function getMe(): Promise<Me> {
  const res = await api.get<Me>("/api/v1/me");
  return res.data;
}

export async function updateNickname(nickname: string): Promise<Me> {
  const res = await api.patch<Me>("/api/v1/me", { nickname });
  return res.data;
}

export async function putAvatar(file: File): Promise<Me> {
  const form = new FormData();
  form.append("file", file);
  const res = await api.put<Me>("/api/v1/me/avatar", form);
  return res.data;
}

export async function deleteAvatar(): Promise<Me> {
  const res = await api.delete<Me>("/api/v1/me/avatar");
  return res.data;
}

export async function getPresence(): Promise<Record<string, Occupancy>> {
  const res = await api.get<{ devices: Record<string, Occupancy> }>("/api/v1/presence");
  return res.data.devices ?? {};
}

export interface SessionApiError {
  status?: number;
  code?: string;
  message: string;
  occupancy?: Occupancy;
}

/** Extracts the structured presence/session error from an axios failure. */
export function parseSessionError(e: unknown): SessionApiError {
  const err = e as {
    response?: { status?: number; data?: { code?: number; message?: string; data?: Occupancy } };
    message?: string;
  };
  const data = err?.response?.data;
  const occupancy = data?.data && typeof data.data === "object" ? data.data : undefined;
  return {
    status: err?.response?.status,
    code: data?.message,
    message: data?.message || err?.message || String(e),
    occupancy,
  };
}

/** Acquires or joins the caller's session on a device (no session header). */
export async function acquireDeviceSession(
  deviceId: string,
  mode: DeviceAccessMode = "control",
  takeover = false,
  ttl?: string,
): Promise<Occupancy> {
  const res = await api.put<Occupancy>(`/api/v1/devices/${encodeURIComponent(deviceId)}/presence`, {
    mode,
    takeover,
    ttl,
  });
  return res.data;
}

/** Renews or updates an existing session identified by its session ID. */
export async function updateDeviceSession(
  deviceId: string,
  sessionId: string,
  body: { mode?: DeviceAccessMode; takeover?: boolean; ttl?: string } = {},
): Promise<Occupancy> {
  void deviceId;
  const res = await api.put<Occupancy>(`/api/v1/devices/${encodeURIComponent(sessionId)}/presence`, body);
  return res.data;
}

/** Ends a session (stop using / release). */
export async function deleteDeviceSession(deviceId: string, sessionId: string): Promise<void> {
  void deviceId;
  await api.delete(`/api/v1/devices/${encodeURIComponent(sessionId)}/presence`);
}

export async function putPresenceBatch(
  devices: Record<string, { mode: DeviceAccessMode; takeover?: boolean }>,
): Promise<Record<string, Occupancy>> {
  const res = await api.put<{ devices: Record<string, Occupancy> }>("/api/v1/presence", { devices });
  return res.data.devices ?? {};
}

export type SessionEventPayload = {
  type: "session" | "session_ended" | "session_updated" | "error";
  session_id?: string;
  device_id?: string;
  mode?: DeviceAccessMode;
  occupancy?: Occupancy;
  code?: string;
  reason?: string;
  by?: { id?: string; name?: string };
};

/**
 * Subscribes to lifecycle events for a device session. The WebSocket
 * connection also keeps the session alive; closing it starts the server's
 * release grace period.
 */
export function connectSessionEvents(
  sessionId: string,
  handlers: {
    onEvent: (event: SessionEventPayload) => void;
    onClose?: () => void;
  },
): () => void {
  let closed = false;
  const socket = new WebSocket(`${baseWSURL}/stream/sessions/${encodeURIComponent(sessionId)}`);
  socket.onmessage = (event) => {
    try {
      handlers.onEvent(JSON.parse(event.data as string) as SessionEventPayload);
    } catch (e) {
      console.error("invalid session event", e);
    }
  };
  socket.onclose = () => {
    if (closed) return;
    closed = true;
    handlers.onClose?.();
  };
  socket.onerror = () => {
    socket.close();
  };
  return () => {
    if (closed) return;
    closed = true;
    socket.close();
  };
}

/**
 * Fetches the generated OpenAPI 3.1 document served at GET /openapi.json.
 * This endpoint returns the document directly rather than the usual
 * {code, message, data} envelope, so it bypasses the axios interceptor.
 */
export async function getOpenAPIDocument(): Promise<OpenAPIDocument> {
  const res = await fetch(`${baseURL}/openapi.json`, {
    credentials: "same-origin",
  });
  if (!res.ok) {
    throw new Error(`failed to load OpenAPI document: ${res.status}`);
  }
  return (await res.json()) as OpenAPIDocument;
}

export async function getAccessConfig(token: string): Promise<AccessConfigResponse> {
  const res = await api.get<AccessConfigResponse>("/api/v1/settings/access", {
    headers: { Authorization: `Bearer ${token}` },
  });
  return res.data;
}

export async function setAccessConfig(token: string, config: AccessConfig): Promise<AccessConfigResponse> {
  const res = await api.put<AccessConfigResponse>("/api/v1/settings/access", config, {
    headers: { Authorization: `Bearer ${token}` },
  });
  return res.data;
}

// Wails 桌面环境的前端由 AssetServer 提供（与 API 不同源），需用绝对地址。
const inWails = isWailsEnv();

export const baseURL = inWails ? "http://localhost:44944" : "";

function getWSURL() {
  if (inWails) {
    return baseURL.replace(/^http/, "ws");
  }
  const loc = window.location;
  const scheme = loc.protocol === "https:" ? "wss:" : "ws:";
  return `${scheme}//${loc.host}`;
}

export const baseWSURL = getWSURL();
// --- MYT cloud-phone config ---
export async function getMYTConfig(token: string): Promise<MYTConfig> {
  const res = await api.get<MYTConfig>("/api/v1/settings/myt", {
    headers: { Authorization: `Bearer ${token}` },
  });
  return res.data;
}

export async function setMYTConfig(token: string, config: MYTConfig): Promise<MYTConfig> {
  const res = await api.put<MYTConfig>("/api/v1/settings/myt", config, {
    headers: { Authorization: `Bearer ${token}` },
  });
  return res.data;
}

// --- Emulator management (Android AVDs and iOS simulators) ---
export async function getEmulatorConfig(token: string): Promise<EmulatorConfigView> {
  const res = await api.get<EmulatorConfigView>("/api/v1/emulator/config", {
    headers: { Authorization: `Bearer ${token}` },
  });
  return res.data;
}

export async function setEmulatorConfig(token: string, config: EmulatorConfig): Promise<EmulatorConfigView> {
  const res = await api.put<EmulatorConfigView>("/api/v1/emulator/config", config, {
    headers: { Authorization: `Bearer ${token}` },
  });
  return res.data;
}

export async function listEmulators(token: string): Promise<EmulatorList> {
  const res = await api.get<EmulatorList>("/api/v1/emulators", {
    headers: { Authorization: `Bearer ${token}` },
  });
  return res.data;
}

export async function createEmulator(token: string, request: EmulatorCreateRequest): Promise<Emulator> {
  const res = await api.post<Emulator>("/api/v1/emulators", request, {
    headers: { Authorization: `Bearer ${token}` },
  });
  return res.data;
}

export async function startEmulator(token: string, id: string): Promise<Emulator> {
  const res = await api.post<Emulator>(`/api/v1/emulators/${encodeURIComponent(id)}/start`, {}, {
    headers: { Authorization: `Bearer ${token}` },
  });
  return res.data;
}

export async function stopEmulator(token: string, id: string): Promise<Emulator> {
  const res = await api.post<Emulator>(`/api/v1/emulators/${encodeURIComponent(id)}/stop`, {}, {
    headers: { Authorization: `Bearer ${token}` },
  });
  return res.data;
}

export async function resetEmulator(token: string, id: string): Promise<Emulator> {
  const res = await api.post<Emulator>(`/api/v1/emulators/${encodeURIComponent(id)}/reset`, {}, {
    headers: { Authorization: `Bearer ${token}` },
  });
  return res.data;
}

export async function deleteEmulator(token: string, id: string): Promise<void> {
  await api.delete(`/api/v1/emulators/${encodeURIComponent(id)}`, {
    headers: { Authorization: `Bearer ${token}` },
  });
}

// --- Device file management ---
function encodeDeviceFilePath(deviceId: string, remotePath: string): string {
  const trimmed = remotePath.replace(/^\/+/, "");
  const encoded = trimmed
    .split("/")
    .filter((segment) => segment.length > 0)
    .map(encodeURIComponent)
    .join("/");
  return `/api/v1/devices/${encodeURIComponent(deviceId)}/files${encoded ? `/${encoded}` : ""}`;
}

export async function listDeviceFiles(deviceId: string, remotePath = "/"): Promise<DeviceFileList> {
  const res = await api.get<DeviceFileList>(encodeDeviceFilePath(deviceId, remotePath));
  return res.data;
}

export async function downloadDeviceFile(deviceId: string, remotePath: string): Promise<Blob> {
  const sessionId = deviceSessions.forDevice(deviceId)?.sessionId;
  const path = encodeDeviceFilePath(deviceId, remotePath).replace(
    `/api/v1/devices/${encodeURIComponent(deviceId)}/`,
    `/api/v1/devices/${encodeURIComponent(sessionId ?? deviceId)}/`,
  );
  const response = await fetch(`${baseURL}${path}`, {
    credentials: "include",
  });
  if (!response.ok) {
    const text = await response.text().catch(() => "");
    throw new Error(text || `download failed (HTTP ${response.status})`);
  }
  return response.blob();
}

export async function uploadDeviceFile(
  deviceId: string,
  remotePath: string,
  file: File,
  onUploadProgress?: (percent: number) => void,
): Promise<void> {
  await api.put(encodeDeviceFilePath(deviceId, remotePath), file, {
    headers: { "Content-Type": "application/octet-stream" },
    onUploadProgress: (event) => {
      if (!onUploadProgress || !event.total) return;
      onUploadProgress(Math.min(100, Math.round((event.loaded / event.total) * 100)));
    },
  });
}

export async function deleteDeviceFile(deviceId: string, remotePath: string): Promise<void> {
  await api.delete(encodeDeviceFilePath(deviceId, remotePath));
}

export async function createDeviceDirectory(deviceId: string, remotePath: string): Promise<void> {
  const trimmed = remotePath.replace(/^\/+/, "");
  const encoded = trimmed
    .split("/")
    .filter((segment) => segment.length > 0)
    .map(encodeURIComponent)
    .join("/");
  await api.put(`/api/v1/devices/${encodeURIComponent(deviceId)}/directories/${encoded}`, {});
}

export const api = axios.create({
  baseURL,
});

/**
 * Sets the per-process desktop token that guards cluster management routes.
 * The desktop server has no management password and enables CORS, so the token
 * is only obtainable through the Wails bridge.
 */
export function setAPIToken(token: string): void {
  if (token) {
    api.defaults.headers.common["X-Uiautodev-Token"] = token;
  } else {
    delete api.defaults.headers.common["X-Uiautodev-Token"];
  }
}

api.interceptors.request.use((config) => {
  const url = config.url ?? "";
  const match = url.match(/^(?:\/api\/v1\/devices|\/proxy\/devices)\/([^/?#]+)/);
  if (!match || url.includes("/presence")) return config;
  let deviceId = match[1];
  try {
    deviceId = decodeURIComponent(deviceId);
  } catch {
    // keep the raw path segment
  }
  const sessionId = deviceSessions.forDevice(deviceId)?.sessionId;
  if (sessionId) {
    config.url = `${match[0].slice(0, match[0].length - match[1].length)}${encodeURIComponent(sessionId)}${url.slice(match[0].length)}`;
  }
  return config;
});

api.interceptors.response.use(
  (response) => {
    const res = response.data;
    if (res.code !== 0) {
      return Promise.reject(new Error(res.message || "Error"));
    }
    return res;
  },
  (error) => {
    return Promise.reject(error);
  },
);
