export const DEVICE_TYPE_LIST = ["vphone", "simulator", "emulator", "cloudphone", "physical", "demo", "myt"] as const;
export type DeviceType = (typeof DEVICE_TYPE_LIST)[number];

export function isDeviceType(value: string | undefined): value is DeviceType {
  return !!value && (DEVICE_TYPE_LIST as readonly string[]).includes(value);
}

/**
 * Derives the concrete device kind from the platform, device props, device
 * id and the backend-reported device_type. The list endpoint returns
 * device_type for known kinds; older servers and slim list entries fall back
 * to the platform, props and id, returning null when no subtype is known.
 */
export function deviceType(
  platform: string | undefined,
  props: Record<string, any> | undefined,
  deviceId = "",
  reportedType?: string,
): DeviceType | null {
  if (isDeviceType(reportedType)) return reportedType;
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
    if (deviceId.startsWith("m-") || props?.cloud_id != null) return "myt";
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
