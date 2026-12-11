// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import { DevicePropsCache } from "./device-props-cache";
import {
  DEVICE_PROPS_EPHEMERAL_TTL_MS,
  DEVICE_PROPS_PHYSICAL_TTL_MS,
  DEVICE_PROPS_STORAGE_KEY,
  devicePropsTTL,
  isDevicePropsValid,
  loadDevicePropsCache,
  mergeDeviceProps,
  saveDevicePropsCache,
} from "./device-props";

function tick() {
  return new Promise((resolve) => setTimeout(resolve, 0));
}

/** Timer doubles the cache can replay, so no test waits for a real delay. */
function fakeTimers() {
  let nextId = 1;
  const tasks = new Map<number, { callback: () => void; ms: number }>();
  return {
    setTimeout(callback: () => void, ms: number) {
      const id = nextId++;
      tasks.set(id, { callback, ms });
      return id;
    },
    clearTimeout(id: number) {
      tasks.delete(id);
    },
    pending(ms: number) {
      return [...tasks.values()].filter((task) => task.ms === ms).length;
    },
    run(ms: number) {
      for (const [id, task] of [...tasks]) {
        if (task.ms !== ms) continue;
        tasks.delete(id);
        task.callback();
      }
    },
  };
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (error: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

function fakeStorage() {
  const memory = new Map<string, string>();
  return {
    getItem: (key: string) => memory.get(key) ?? null,
    setItem: (key: string, value: string) => {
      memory.set(key, value);
    },
  };
}

test("devicePropsTTL expires reused serials sooner", () => {
  expect(devicePropsTTL("R5CT12345")).toBe(DEVICE_PROPS_PHYSICAL_TTL_MS);
  expect(devicePropsTTL("emulator-5554")).toBe(DEVICE_PROPS_EPHEMERAL_TTL_MS);
  expect(devicePropsTTL("192.168.1.5:5555")).toBe(DEVICE_PROPS_EPHEMERAL_TTL_MS);
});

test("isDevicePropsValid honours the expiry", () => {
  const entry = { props: { model: "Pixel" }, expiresAt: 1000 };
  expect(isDevicePropsValid(entry, 999)).toBe(true);
  expect(isDevicePropsValid(entry, 1000)).toBe(false);
  expect(isDevicePropsValid(undefined, 0)).toBe(false);
});

test("mergeDeviceProps keeps the list props and applies the cached ones", () => {
  const listProps = { serial: "one" };
  expect(mergeDeviceProps(listProps, { props: { model: "Pixel" }, expiresAt: 0 })).toEqual({
    serial: "one",
    model: "Pixel",
  });
  // Without a cache entry the list props are returned untouched.
  expect(mergeDeviceProps(listProps, undefined)).toBe(listProps);
});

test("loadDevicePropsCache drops expired entries", () => {
  const storage = fakeStorage();
  saveDevicePropsCache(storage, {
    fresh: { props: { model: "Pixel" }, expiresAt: 2000 },
    stale: { props: { model: "Old" }, expiresAt: 500 },
  });
  expect(loadDevicePropsCache(storage, 1000)).toEqual({
    fresh: { props: { model: "Pixel" }, expiresAt: 2000 },
  });
  expect(loadDevicePropsCache(storage, 2000)).toEqual({});
});

test("loadDevicePropsCache survives corrupt storage", () => {
  const storage = fakeStorage();
  storage.setItem(DEVICE_PROPS_STORAGE_KEY, "{not json");
  expect(loadDevicePropsCache(storage, 0)).toEqual({});
  expect(loadDevicePropsCache(undefined, 0)).toEqual({});
});

test("a pending read is started once and ends the loading state", async () => {
  const calls: string[] = [];
  const gate = deferred<{ props: Record<string, any> }>();
  const cache = new DevicePropsCache({
    entries: {},
    fetch: (id) => {
      calls.push(id);
      return gate.promise;
    },
  });
  const device = { id: "d1", props: { serial: "R5CT123" } };

  cache.ensure([device]);
  cache.ensure([device]);
  expect(calls).toEqual(["d1"]);
  expect(cache.isLoading(device)).toBe(true);

  gate.resolve({ props: { model: "Pixel" } });
  await tick();
  expect(cache.props(device).model).toBe("Pixel");
  expect(cache.isLoading(device)).toBe(false);
});

test("a failed read keeps the previous props and retries after the delay", async () => {
  const timers = fakeTimers();
  let now = 1000;
  let fail = false;
  const calls: string[] = [];
  const cache = new DevicePropsCache({
    entries: {},
    now: () => now,
    timers,
    retryDelayMs: 1000,
    timeoutMs: 60000,
    fetch: async (id) => {
      calls.push(id);
      if (fail) throw new Error("offline");
      return { props: { model: "Pixel" } };
    },
  });
  const device = { id: "d1", props: { serial: "R5CT123" } };

  cache.ensure([device]);
  await tick();
  expect(cache.props(device).model).toBe("Pixel");

  fail = true;
  now += DEVICE_PROPS_PHYSICAL_TTL_MS; // the cached entry expired
  cache.ensure([device]);
  await tick();
  expect(calls).toHaveLength(2);
  // The old model stays visible instead of falling back to N/A.
  expect(cache.props(device).model).toBe("Pixel");
  expect(cache.isLoading(device)).toBe(false);
  // 30s backoff: no read until the retry timer fires.
  expect(timers.pending(1000)).toBe(1);

  now += 1000;
  timers.run(1000);
  await tick();
  expect(calls).toHaveLength(3);

  cache.cancel();
});

test("a retry is dropped once the device left the list", async () => {
  const timers = fakeTimers();
  let now = 1000;
  const calls: string[] = [];
  const cache = new DevicePropsCache({
    entries: {},
    now: () => now,
    timers,
    retryDelayMs: 1000,
    timeoutMs: 60000,
    fetch: async (id) => {
      calls.push(id);
      throw new Error("unplugged");
    },
  });
  const device = { id: "d1", props: { serial: "R5CT123" } };

  cache.ensure([device]);
  await tick();
  expect(calls).toHaveLength(1);
  expect(timers.pending(1000)).toBe(1);

  cache.ensure([]); // the device disappeared from the list
  now += 1000;
  timers.run(1000);
  await tick();
  expect(calls).toHaveLength(1);
});

test("reads are limited to the concurrency limit", async () => {
  const gates = new Map<string, ReturnType<typeof deferred<{ props: Record<string, any> }>>>();
  const started: string[] = [];
  const cache = new DevicePropsCache({
    entries: {},
    maxConcurrent: 4,
    fetch: (id) => {
      started.push(id);
      const gate = deferred<{ props: Record<string, any> }>();
      gates.set(id, gate);
      return gate.promise;
    },
  });
  const devices = Array.from({ length: 10 }, (_, index) => ({
    id: `d${index}`,
    props: { serial: `S${index}` },
  }));

  cache.ensure(devices);
  expect(started).toHaveLength(4);

  gates.get("d0")!.resolve({ props: { model: "Pixel" } });
  await tick();
  expect(started).toHaveLength(5);
  expect(started).toContain("d4");

  cache.cancel();
});

test("cancel aborts the read and drops the scheduled retry", async () => {
  const timers = fakeTimers();
  const signals: AbortSignal[] = [];
  const cache = new DevicePropsCache({
    entries: {},
    timers,
    retryDelayMs: 1000,
    timeoutMs: 60000,
    fetch: (_id, signal) =>
      new Promise((_resolve, reject) => {
        if (!signal) return;
        signals.push(signal);
        signal.addEventListener("abort", () => reject(new Error("aborted")));
      }),
  });
  const device = { id: "d1", props: { serial: "R5CT123" } };

  cache.ensure([device]);
  expect(signals).toHaveLength(1);

  cache.cancel();
  expect(signals[0].aborted).toBe(true);
  await tick();
  expect(timers.pending(1000)).toBe(0);
  expect(cache.props(device)).toEqual({ serial: "R5CT123" });
});

test("a hanging read is aborted by the timeout and retried", async () => {
  const timers = fakeTimers();
  let now = 1000;
  const calls: string[] = [];
  const cache = new DevicePropsCache({
    entries: {},
    now: () => now,
    timers,
    retryDelayMs: 1000,
    timeoutMs: 5000,
    fetch: (id, signal) => {
      calls.push(id);
      return new Promise((_resolve, reject) => {
        signal?.addEventListener("abort", () => reject(new Error("timed out")));
      });
    },
  });
  const device = { id: "d1", props: { serial: "R5CT123" } };

  cache.ensure([device]);
  expect(calls).toHaveLength(1);

  timers.run(5000); // the request timeout fires
  await tick();
  expect(cache.isLoading(device)).toBe(false);
  expect(timers.pending(1000)).toBe(1);

  now += 1000;
  timers.run(1000); // the retry starts another read
  await tick();
  expect(calls).toHaveLength(2);

  cache.cancel();
});
