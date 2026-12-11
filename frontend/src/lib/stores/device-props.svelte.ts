import { getDeviceInfo } from "$lib/api/api";
import type { APIDevice } from "$lib/api/schemas";
import { DevicePropsCache } from "./device-props-cache";
import { loadDevicePropsCache, saveDevicePropsCache } from "./device-props";

const storage = typeof window === "undefined" ? undefined : window.localStorage;

/** Reactive cache shared by the list pages; the cache class mutates it in place. */
let entries = $state(loadDevicePropsCache(storage));

const cache = new DevicePropsCache({
  entries,
  fetch: (deviceId, signal) => getDeviceInfo(deviceId, signal),
  persist: () => saveDevicePropsCache(storage, entries),
});

/**
 * Starts a background read for every local device whose cached props are
 * missing or expired. Remote devices already carry the props of the master
 * snapshot, so they are skipped.
 */
export function ensureDeviceProps(devices: APIDevice[]): void {
  cache.ensure(devices);
}

/** List props with the cached model/product of the device applied. */
export function deviceProps(device: APIDevice | undefined): Record<string, any> {
  if (!device) return {};
  return cache.props(device);
}

/**
 * True while a device still has no cached props and a read is pending. A
 * failed read ends the loading state and shows the placeholder value instead.
 */
export function isDevicePropsLoading(device: APIDevice | undefined): boolean {
  return cache.isLoading(device);
}

/** Stops pending retries and in-flight reads; call from `onDestroy`. */
export function cancelDeviceProps(): void {
  cache.cancel();
}
