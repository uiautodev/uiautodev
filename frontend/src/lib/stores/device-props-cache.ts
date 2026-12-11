/**
 * Background reader for the device list props. The list endpoint only returns
 * the serial, so each device is read through `/api/v1/devices/{id}` and the
 * result is cached. This is a plain class (no Svelte runes) so the dedupe,
 * retry and persistence rules can be tested without a component.
 */
import {
  DEVICE_PROPS_MAX_CONCURRENT_READS,
  DEVICE_PROPS_REQUEST_TIMEOUT_MS,
  DEVICE_PROPS_RETRY_DELAY_MS,
  devicePropsTTL,
  isDevicePropsValid,
  mergeDeviceProps,
  type DevicePropsCacheEntry,
} from "./device-props";

/** The device fields the cache needs; `APIDevice` is assignable to it. */
export interface CachedDevice {
  id: string;
  remote?: boolean;
  props?: Record<string, any>;
}

export type DevicePropsFetcher = (
  deviceId: string,
  signal?: AbortSignal,
) => Promise<{ props?: Record<string, any> } | undefined>;

/** Timer hooks; tests replay the callbacks instead of waiting. */
export interface DevicePropsTimers {
  setTimeout(callback: () => void, ms: number): any;
  clearTimeout(id: any): void;
}

export interface DevicePropsCacheOptions {
  /** Cache object the class mutates in place (a `$state` proxy in the app). */
  entries: Record<string, DevicePropsCacheEntry>;
  fetch: DevicePropsFetcher;
  persist?: () => void;
  now?: () => number;
  timers?: DevicePropsTimers;
  retryDelayMs?: number;
  timeoutMs?: number;
  maxConcurrent?: number;
}

const defaultTimers: DevicePropsTimers = {
  setTimeout: (callback, ms) => setTimeout(callback, ms),
  clearTimeout: (id) => clearTimeout(id),
};

export class DevicePropsCache {
  private readonly entries: Record<string, DevicePropsCacheEntry>;
  private readonly fetch: DevicePropsFetcher;
  private readonly persist: () => void;
  private readonly now: () => number;
  private readonly timers: DevicePropsTimers;
  private readonly retryDelayMs: number;
  private readonly timeoutMs: number;
  private readonly maxConcurrent: number;

  /** Devices whose read is queued or running, so a push cannot double-read. */
  private pending: Record<string, boolean> = {};
  private queue: CachedDevice[] = [];
  private active = 0;
  private retryTimers: Record<string, any> = {};
  private controllers: Record<string, AbortController> = {};
  /** Ids of the latest list; a retry for a removed device is dropped. */
  private knownIds: Set<string> = new Set();
  /** Bumped by cancel() so reads that finish late write nothing. */
  private generation = 0;

  constructor(options: DevicePropsCacheOptions) {
    this.entries = options.entries;
    this.fetch = options.fetch;
    this.persist = options.persist ?? (() => {});
    this.now = options.now ?? (() => Date.now());
    this.timers = options.timers ?? defaultTimers;
    this.retryDelayMs = options.retryDelayMs ?? DEVICE_PROPS_RETRY_DELAY_MS;
    this.timeoutMs = options.timeoutMs ?? DEVICE_PROPS_REQUEST_TIMEOUT_MS;
    this.maxConcurrent = options.maxConcurrent ?? DEVICE_PROPS_MAX_CONCURRENT_READS;
  }

  /**
   * Starts a background read for every local device whose cached props are
   * missing or expired. Remote devices already carry the props of the master
   * snapshot, so they are skipped.
   */
  ensure(devices: CachedDevice[]): void {
    const now = this.now();
    const ids = new Set<string>();
    for (const device of devices) {
      if (device?.id) ids.add(device.id);
    }
    this.knownIds = ids;
    for (const device of devices) {
      if (!device?.id || device.remote) continue;
      if (this.pending[device.id]) continue;
      if (isDevicePropsValid(this.entries[device.id], now)) continue;
      this.enqueue(device);
    }
  }

  /** List props with the cached model/product of the device applied. */
  props(device: CachedDevice | undefined): Record<string, any> {
    if (!device) return {};
    return mergeDeviceProps(device.props ?? {}, this.entries[device.id]);
  }

  /**
   * True while a device still has no cached props and a read is pending. A
   * failed read ends the loading state and shows the placeholder value instead.
   */
  isLoading(device: CachedDevice | undefined): boolean {
    if (!device || device.remote) return false;
    const entry = this.entries[device.id];
    if (entry?.props?.model) return false;
    return !isDevicePropsValid(entry, this.now());
  }

  /** Aborts in-flight reads and drops retries; a later ensure() starts again. */
  cancel(): void {
    this.generation++;
    for (const controller of Object.values(this.controllers)) controller.abort();
    this.controllers = {};
    for (const timer of Object.values(this.retryTimers)) this.timers.clearTimeout(timer);
    this.retryTimers = {};
    this.queue = [];
    this.pending = {};
    this.active = 0;
  }

  private enqueue(device: CachedDevice): void {
    if (this.pending[device.id]) return;
    this.pending[device.id] = true;
    this.queue.push(device);
    this.pump();
  }

  private pump(): void {
    while (this.active < this.maxConcurrent && this.queue.length > 0) {
      const device = this.queue.shift()!;
      // cancel() may have dropped the entry between queueing and starting.
      if (!this.pending[device.id]) continue;
      const generation = this.generation;
      this.active++;
      void this.read(device).finally(() => {
        // cancel() resets the counter; reads it aborted must not drive it
        // negative and let a later ensure() exceed the limit.
        if (generation === this.generation) this.active--;
        this.pump();
      });
    }
  }

  private async read(device: CachedDevice): Promise<void> {
    const generation = this.generation;
    const id = device.id;
    const previous = this.entries[id];
    const controller = new AbortController();
    this.controllers[id] = controller;
    // One signal per read: the timeout and cancel() must both end the request,
    // otherwise a hanging request keeps the placeholder pulsing forever.
    const timeout = this.timers.setTimeout(() => controller.abort(), this.timeoutMs);
    try {
      const info = await this.fetch(id, controller.signal);
      if (generation !== this.generation) return;
      this.entries[id] = {
        props: info?.props ?? {},
        expiresAt: this.now() + devicePropsTTL(String(device.props?.serial ?? "")),
      };
      this.clearRetry(id);
      this.persist();
    } catch {
      if (generation !== this.generation) return;
      // Keep the last known props and retry later, so an unplugged or busy
      // device does not trigger a read on every list push.
      this.entries[id] = {
        props: previous?.props ?? {},
        expiresAt: this.now() + this.retryDelayMs,
      };
      this.persist();
      this.scheduleRetry(device);
    } finally {
      this.timers.clearTimeout(timeout);
      // A cancelled read must not release the slot of a newer read of the
      // same device that cancel() already allowed.
      if (generation === this.generation) {
        delete this.controllers[id];
        delete this.pending[id];
      }
    }
  }

  private scheduleRetry(device: CachedDevice): void {
    this.clearRetry(device.id);
    this.retryTimers[device.id] = this.timers.setTimeout(() => {
      delete this.retryTimers[device.id];
      const now = this.now();
      // The device left the list, another read already refreshed it, or the
      // page was cancelled: nothing to do.
      if (!this.knownIds.has(device.id)) return;
      if (this.pending[device.id]) return;
      if (isDevicePropsValid(this.entries[device.id], now)) return;
      this.enqueue(device);
    }, this.retryDelayMs);
  }

  private clearRetry(id: string): void {
    const timer = this.retryTimers[id];
    if (timer === undefined) return;
    this.timers.clearTimeout(timer);
    delete this.retryTimers[id];
  }
}
