// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import type { Occupancy } from "$lib/api/schemas";
import { canStopUsing, stopUsingSession } from "./device-stop-using";

function occupancy(overrides: Partial<Occupancy>): Occupancy {
  return {
    device_id: "d-demo",
    state: "free",
    in_use: false,
    mine: false,
    takeover: "none",
    policy: "none",
    can_takeover: false,
    can_observe: true,
    ...overrides,
  } as Occupancy;
}

function deferred<T = void>() {
  let resolve!: (value: T | PromiseLike<T>) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

test("the stop action is offered only while holding a control session", () => {
  expect(canStopUsing(occupancy({ state: "mine", in_use: true, mine: true }))).toBe(true);
  expect(canStopUsing(occupancy({ state: "shared", in_use: true, mine: true }))).toBe(true);
});

test("free, read-only, busy and desktop states do not show the stop action", () => {
  expect(canStopUsing(null)).toBe(false);
  expect(canStopUsing(undefined)).toBe(false);
  expect(canStopUsing(occupancy({ state: "free" }))).toBe(false);
  expect(canStopUsing(occupancy({ state: "readonly", in_use: false }))).toBe(false);
  expect(canStopUsing(occupancy({ state: "readonly", in_use: true }))).toBe(false);
  expect(canStopUsing(occupancy({ state: "busy", in_use: true }))).toBe(false);
  expect(canStopUsing(occupancy({ state: "preempted", in_use: true }))).toBe(false);
  expect(canStopUsing(occupancy({ state: "mine", in_use: true, mine: false }))).toBe(false);
});

test("stopping marks stopped, waits for an in-flight heartbeat, then releases", async () => {
  const inFlight = deferred<void>();
  const events: string[] = [];
  let stopped = false;

  const done = stopUsingSession({
    setStopped: (value) => {
      stopped = value;
      events.push(`stopped:${value}`);
    },
    stopHeartbeat: () => events.push(`stopHeartbeat:${stopped}`),
    waitForHeartbeat: async () => {
      events.push(`wait:${stopped}`);
      await inFlight.promise;
      events.push("heartbeat-finished");
    },
    release: async () => {
      events.push(`release:${stopped}`);
    },
    startHeartbeat: () => events.push("startHeartbeat"),
    isReady: () => true,
  });

  expect(stopped).toBe(true);
  expect(events).toEqual(["stopped:true", "stopHeartbeat:true", "wait:true"]);

  inFlight.resolve();
  await done;

  expect(events).toEqual([
    "stopped:true",
    "stopHeartbeat:true",
    "wait:true",
    "heartbeat-finished",
    "release:true",
  ]);
});

test("a failed release restores heartbeat and the stopped flag", async () => {
  const failure = new Error("release failed");
  const events: string[] = [];
  let stopped = false;

  let caught: unknown;
  try {
    await stopUsingSession({
      setStopped: (value) => {
        stopped = value;
        events.push(`stopped:${value}`);
      },
      stopHeartbeat: () => events.push("stopHeartbeat"),
      waitForHeartbeat: async () => {},
      release: async () => {
        events.push("release");
        throw failure;
      },
      startHeartbeat: () => events.push(`startHeartbeat:${stopped}`),
      isReady: () => true,
    });
  } catch (e) {
    caught = e;
  }

  expect(caught).toBe(failure);
  expect(stopped).toBe(false);
  expect(events).toEqual(["stopped:true", "stopHeartbeat", "release", "stopped:false", "startHeartbeat:false"]);
});

test("a failed release does not resume heartbeat while the page is not ready", async () => {
  let started = 0;
  let caught: unknown;
  try {
    await stopUsingSession({
      setStopped: () => {},
      stopHeartbeat: () => {},
      waitForHeartbeat: async () => {},
      release: async () => {
        throw new Error("release failed");
      },
      startHeartbeat: () => {
        started += 1;
      },
      isReady: () => false,
    });
  } catch (e) {
    caught = e;
  }

  expect(caught).toBeInstanceOf(Error);
  expect(started).toBe(0);
});

test("DeviceGuard ignores heartbeat responses after stopping and wires the stop helper", async () => {
  const source = await Bun.file(new URL("./DeviceGuard.svelte", import.meta.url)).text();

  expect(source).toContain("export async function stopUsing(): Promise<boolean>");
  expect(source).not.toContain("export async function stopUsing(): Promise<void>");
  expect(source).toContain("stopUsingSession({");
  expect(source).toContain("waitForHeartbeat: () => heartbeatInFlight ?? Promise.resolve(),");
  expect(source).toContain("release: () => deleteDevicePresence(deviceId),");
  expect(source).toContain("isReady: () => ready && alive,");
  expect(source).toContain("alive = false;");
  expect(source).toContain("if (!ready || stopped) return Promise.resolve();");
  const heartbeatBody = source.slice(
    source.indexOf("function heartbeatOnce()"),
    source.indexOf("function startHeartbeat()"),
  );
  expect(heartbeatBody).toContain("const next = await putDevicePresence(deviceId, mode);");
  expect(heartbeatBody).toContain("if (stopped) return;\n        emit(next);");
  expect(heartbeatBody).toContain("} catch (e) {\n        if (stopped) return;\n        handleError(e);");
});

test("device header shows the stop button for control and returns to the list", async () => {
  const source = await Bun.file(new URL("../../../routes/device/[id]/+page.svelte", import.meta.url)).text();

  expect(source).toContain('import { canStopUsing } from "$lib/components/device/device-stop-using";');
  expect(source).toContain("{#if canStopUsing(presence)}");
  expect(source).toContain('$t("presence.stopUsing")');
  expect(source).toContain("disabled={stopping}");
  expect(source).toContain("bind:this={guard}");
  expect(source).toContain("const stopped = await guard.stopUsing();");
  expect(source).toContain('if (stopped) goto("/");');
  expect(source).toContain('$t("presence.stopUsingFailed")');
});

test("device list offers stop for own control occupancy and clears the row", async () => {
  const source = await Bun.file(new URL("../../../routes/+page.svelte", import.meta.url)).text();

  expect(source).toContain('import { canStopUsing } from "$lib/components/device/device-stop-using";');
  expect(source).toContain("{#if canStopUsing(device.occupancy)}");
  expect(source).toContain("onclick={() => stopUsingDevice(device)}");
  expect(source).toContain("disabled={stoppingIds[device.id]}");
  expect(source).toContain('$t("presence.stopUsing")');
  expect(source).toContain("await deleteDevicePresence(device.id);");
  expect(source).toContain('if (device.occupancy?.state !== "mine") return device;');
  expect(source).toContain('$t("presence.stopUsingFailed")');
});

test("stop action labels exist in every locale", async () => {
  for (const locale of ["zh-CN", "en"]) {
    const path = new URL(`../../i18n/locales/${locale}.json`, import.meta.url);
    const messages = await Bun.file(path).json();
    for (const key of ["stopUsing", "stopUsingFailed"]) {
      expect(messages.presence[key]).toBeString();
      expect(messages.presence[key]).not.toBe("");
    }
  }
});
