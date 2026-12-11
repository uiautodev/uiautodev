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
