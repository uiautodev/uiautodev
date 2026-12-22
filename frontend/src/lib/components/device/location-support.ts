/**
 * Whether the device supports setting a simulated location from the dashboard.
 *
 * All iOS device kinds are supported (physical iPhone through go-ios native
 * control / RSD instruments / lockdown simlocation, simulators through simctl
 * and vphone through its machine socket), MYT cloud phones use the container
 * API, and Android is supported only on emulators.
 */
export function supportsDeviceLocation(
  platform: string,
  deviceId: string,
  props?: Record<string, any>,
  deviceType?: string,
): boolean {
  if (deviceType === "myt" || platform === "myt") return true;
  if (platform === "ios") return true;
  if (platform !== "android") return false;
  if (deviceType === "emulator" || props?.emulator === true) return true;
  const serial = typeof props?.serial === "string" ? props.serial : "";
  return serial.startsWith("emulator-") || deviceId.includes("emulator-");
}

/** Whether the platform can clear a simulated location after setting it. */
export function supportsLocationClear(platform: string, deviceType?: string): boolean {
  if (deviceType === "myt" || platform === "myt") return false;
  return platform !== "android";
}

export interface LocationPreset {
  id: string;
  labelKey: string;
  latitude: number;
  longitude: number;
}

/** Common countries shown as one-tap buttons on the location card. */
export const LOCATION_PRESETS: readonly LocationPreset[] = [
  { id: "brazil", labelKey: "device.location.presets.brazil", latitude: -23.5505, longitude: -46.6333 },
  { id: "mexico", labelKey: "device.location.presets.mexico", latitude: 19.4326, longitude: -99.1332 },
  { id: "usa", labelKey: "device.location.presets.usa", latitude: 40.7128, longitude: -74.006 },
  { id: "china", labelKey: "device.location.presets.china", latitude: 39.9042, longitude: 116.4074 },
  { id: "australia", labelKey: "device.location.presets.australia", latitude: -33.8688, longitude: 151.2093 },
  { id: "uk", labelKey: "device.location.presets.uk", latitude: 51.5074, longitude: -0.1278 },
];

/** Parses a location input value and returns null when it is out of range. */
export function parseLocationCoordinate(
  raw: string | number | null | undefined,
  min: number,
  max: number,
): number | null {
  const trimmed = String(raw ?? "").trim();
  if (!trimmed) return null;
  const value = Number(trimmed);
  if (!Number.isFinite(value) || value < min || value > max) return null;
  return value;
}
