/**
 * Whether the device supports setting a simulated location from the dashboard.
 *
 * All iOS device kinds are supported (physical iPhone through WebDriverAgent,
 * simulators through simctl and vphone through its machine socket); Android is
 * supported only on emulators.
 */
export function supportsDeviceLocation(
  platform: string,
  deviceId: string,
  props?: Record<string, any>,
): boolean {
  if (platform === "ios") return true;
  if (platform !== "android") return false;
  if (props?.emulator === true) return true;
  const serial = typeof props?.serial === "string" ? props.serial : "";
  return serial.startsWith("emulator-") || deviceId.includes("emulator-");
}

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
