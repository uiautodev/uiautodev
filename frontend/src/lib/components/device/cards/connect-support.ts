import type { DeviceConnectInfo } from "$lib/api/schemas";

// Physical iOS devices on this major version and newer use native control and
// expose no WebDriverAgent forwarding endpoint.
const NATIVE_CONTROL_MIN_MAJOR = 27;

/** Extracts the leading major version from strings like "27.0" or "26.6.2". */
export function iosMajorVersion(version: unknown): number {
  const major = Number.parseInt(String(version ?? "").split(".")[0] ?? "", 10);
  return Number.isFinite(major) ? major : 0;
}

/**
 * Whether GET /connect returns a usable forwarding endpoint: adb for Android
 * and MYT, WDA/devicekit for iOS except vphone and iOS 27+ native control.
 */
export function supportsDeviceConnect(platform: string, deviceType: string, props?: Record<string, any>): boolean {
  if (platform === "android" || platform === "myt") return true;
  if (platform !== "ios") return false;
  if (deviceType === "vphone") return false;
  if (deviceType === "physical" && iosMajorVersion(props?.os_version) >= NATIVE_CONTROL_MIN_MAJOR) {
    return false;
  }
  return true;
}

/** The value the card shows and copies for a connect endpoint. */
export function connectCommand(info: Pick<DeviceConnectInfo, "endpoint" | "transport"> | null): string {
  if (!info) return "";
  // adb endpoints are attached with a shell command; WDA/devicekit endpoints
  // are used as an address in the debug tool.
  return info.transport === "adb" ? `adb connect ${info.endpoint}` : info.endpoint;
}
