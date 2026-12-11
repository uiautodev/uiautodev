import { getDeviceInfo } from "$lib/api/api";
import type { APIDevice } from "$lib/api/schemas";
import {
  DEVICE_PROPS_RETRY_DELAY_MS,
  devicePropsTTL,
  isDevicePropsValid,
  mergeDeviceProps,
  type DevicePropsCacheEntry,
} from "./device-props";

const STORAGE_KEY = "device-props-cache";

/** Reads the persisted cache and drops entries whose TTL already passed. */
function loadEntries(): Record<string, DevicePropsCacheEntry> {
  if (typeof window === "undefined") return {};
  try {
    const raw = window.localStorage.getItem(STORAGE_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw) as Record<string, DevicePropsCacheEntry>;
    const now = Date.now();
    return Object.fromEntries(
      Object.entries(parsed).filter(([, entry]) => isDevicePropsValid(entry, now)),
    );
  } catch {
    return {};
  }
}

let entries = $state<Record<string, DevicePropsCacheEntry>>(loadEntries());
let inFlight = $state<Record<string, boolean>>({});

function persist(): void {
  if (typeof window === "undefined") return;
  try {
    window.localStorage.setItem(STORAGE_KEY, JSON.stringify(entries));
  } catch {
    // Storage can fail (quota, private mode); the in-memory cache still works.
  }
}

async function refreshDeviceProps(device: APIDevice): Promise<void> {
  const previous = entries[device.id];
  try {
    const info = await getDeviceInfo(device.id);
    entries[device.id] = {
      props: info?.props ?? {},
      expiresAt: Date.now() + devicePropsTTL(String(device.props?.serial ?? "")),
    };
  } catch {
    // Keep the last known props and retry later, so an unplugged or busy device
    // does not trigger a read on every list push.
    entries[device.id] = {
      props: previous?.props ?? {},
      expiresAt: Date.now() + DEVICE_PROPS_RETRY_DELAY_MS,
    };
  } finally {
    delete inFlight[device.id];
  }
  persist();
}

/**
 * Starts a background read for every local device whose cached props are
 * missing or expired. Remote devices already carry the props of the master
 * snapshot, so they are skipped.
 */
export function ensureDeviceProps(devices: APIDevice[]): void {
  const now = Date.now();
  for (const device of devices) {
    if (!device?.id || device.remote || inFlight[device.id]) continue;
    if (isDevicePropsValid(entries[device.id], now)) continue;
    inFlight[device.id] = true;
    void refreshDeviceProps(device);
  }
}

/** List props with the cached model/product of the device applied. */
export function deviceProps(device: APIDevice | undefined): Record<string, any> {
  if (!device) return {};
  return mergeDeviceProps(device.props ?? {}, entries[device.id]);
}

/**
 * True while a device still has no cached props and a read is pending. A
 * failed read ends the loading state and shows the placeholder value instead.
 */
export function isDevicePropsLoading(device: APIDevice | undefined): boolean {
  if (!device || device.remote) return false;
  const entry = entries[device.id];
  if (entry?.props?.model) return false;
  return !isDevicePropsValid(entry);
}
