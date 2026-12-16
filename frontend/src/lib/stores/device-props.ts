/**
 * Cache helpers for the device list props (model/product). The list endpoint
 * only returns the serial, so the page reads the slow props per device in the
 * background and keeps them in the browser instead of the server.
 */
export interface DevicePropsCacheEntry {
  props: Record<string, any>;
  expiresAt: number;
}

/** A physical device keeps its serial, so its props stay valid for long. */
export const DEVICE_PROPS_PHYSICAL_TTL_MS = 7 * 24 * 60 * 60 * 1000;
/** Emulator and network serials can be reused by another device. */
export const DEVICE_PROPS_EPHEMERAL_TTL_MS = 5 * 60 * 1000;
/** A failed read is retried after this delay, not on every list push. */
export const DEVICE_PROPS_RETRY_DELAY_MS = 30 * 1000;
/** A hanging read would otherwise keep the loading placeholder forever. */
export const DEVICE_PROPS_REQUEST_TIMEOUT_MS = 15 * 1000;
/** Parallel device reads; the server really opens adb/idevice per request. */
export const DEVICE_PROPS_MAX_CONCURRENT_READS = 4;
/**
 * localStorage key of the props cache. Bump the version when a new prop is
 * added so old entries without it are refetched instead of staying N/A until
 * their TTL expires.
 */
export const DEVICE_PROPS_STORAGE_KEY = "device-props-cache-v2";

/** Cache duration for a serial; emulator and `host:port` serials are reused. */
export function devicePropsTTL(serial: string): number {
  return serial.startsWith("emulator-") || serial.includes(":")
    ? DEVICE_PROPS_EPHEMERAL_TTL_MS
    : DEVICE_PROPS_PHYSICAL_TTL_MS;
}

/** True when a cached entry may still be used without reading the device. */
export function isDevicePropsValid(
  entry: DevicePropsCacheEntry | undefined,
  now = Date.now(),
): boolean {
  return !!entry && now < entry.expiresAt;
}

/** List props with the cached values applied over them. */
export function mergeDeviceProps(
  props: Record<string, any>,
  entry: DevicePropsCacheEntry | undefined,
): Record<string, any> {
  return entry ? { ...props, ...entry.props } : props;
}

/** The subset of `Storage` the cache needs, so tests can pass a fake. */
export interface DevicePropsStorage {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
}

/** Reads the persisted cache and drops entries whose TTL already passed. */
export function loadDevicePropsCache(
  storage: DevicePropsStorage | undefined,
  now = Date.now(),
): Record<string, DevicePropsCacheEntry> {
  if (!storage) return {};
  try {
    const raw = storage.getItem(DEVICE_PROPS_STORAGE_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw) as Record<string, DevicePropsCacheEntry>;
    return Object.fromEntries(
      Object.entries(parsed).filter(([, entry]) => isDevicePropsValid(entry, now)),
    );
  } catch {
    // Corrupt storage must not break the list; start with an empty cache.
    return {};
  }
}

/** Writes the cache; storage failures (quota, private mode) are ignored. */
export function saveDevicePropsCache(
  storage: DevicePropsStorage | undefined,
  entries: Record<string, DevicePropsCacheEntry>,
): void {
  if (!storage) return;
  try {
    storage.setItem(DEVICE_PROPS_STORAGE_KEY, JSON.stringify(entries));
  } catch {
    // The in-memory cache still works when persistence is unavailable.
  }
}
