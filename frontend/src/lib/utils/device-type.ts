export const DEVICE_TYPE_LIST = ["vphone", "simulator", "emulator", "physical", "demo"] as const;
export type DeviceType = (typeof DEVICE_TYPE_LIST)[number];

/**
 * Derives the concrete device kind from the platform and device props.
 * Platforms without subtype markers return null so the list can fall back to
 * the platform name.
 */
export function deviceType(
  platform: string | undefined,
  props: Record<string, any> | undefined,
): DeviceType | null {
  if (!platform) return null;
  if (platform === "demo") return "demo";
  if (platform === "ios") {
    if (props?.vphone === true) return "vphone";
    if (props?.simulator === true) return "simulator";
    return "physical";
  }
  if (platform === "android") {
    if (props?.emulator === true) return "emulator";
    return "physical";
  }
  return null;
}

export function deviceTypeLabelKey(type: DeviceType): string {
  return `home.deviceType.${type}`;
}
