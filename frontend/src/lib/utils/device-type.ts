export const DEVICE_TYPE_LIST = ["vphone", "simulator", "emulator", "physical", "demo", "myt"] as const;
export type DeviceType = (typeof DEVICE_TYPE_LIST)[number];

/**
 * Derives the concrete device kind from the platform, device props and device
 * id. The list endpoint only returns the serial, so iOS and Android fall back
 * to null until the detailed props confirm a type; platforms without subtype
 * markers also return null so the list can fall back to the platform name.
 */
export function deviceType(
  platform: string | undefined,
  props: Record<string, any> | undefined,
  deviceId = "",
): DeviceType | null {
  if (!platform) return null;
  if (platform === "demo") return "demo";
  if (platform === "myt") return "myt";
  if (platform === "ios") {
    if (props?.vphone === true) return "vphone";
    if (props?.simulator === true) return "simulator";
    // iOS info props always include the UDID, while the list only has serial.
    return typeof props?.udid === "string" && props.udid !== "" ? "physical" : null;
  }
  if (platform === "android") {
    if (props?.emulator === true) return "emulator";
    const serial = typeof props?.serial === "string" ? props.serial : "";
    if (serial.startsWith("emulator-") || deviceId.includes("emulator-")) return "emulator";
    // Android info props always include the emulator boolean once loaded.
    return props?.emulator === false ? "physical" : null;
  }
  return null;
}

export function deviceTypeLabelKey(type: DeviceType): string {
  return `home.deviceType.${type}`;
}
