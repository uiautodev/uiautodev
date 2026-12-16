// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import type { Occupancy } from "$lib/api/schemas";
import { canStopUsing } from "./device-stop-using";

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

test("stopping halts the heartbeat, releases presence and clears occupancy", async () => {
  const source = await Bun.file(new URL("./DeviceGuard.svelte", import.meta.url)).text();

  expect(source).toContain("export async function stopUsing()");
  expect(source).toContain("deleteDevicePresence(deviceId)");
  expect(source).toContain("if (!ready || stopped) return;");
  const stopBody = source.slice(source.indexOf("export async function stopUsing()"));
  const releaseAt = stopBody.indexOf("stopHeartbeat()");
  const deleteAt = stopBody.indexOf("deleteDevicePresence(deviceId)");
  expect(releaseAt).toBeGreaterThanOrEqual(0);
  expect(deleteAt).toBeGreaterThan(releaseAt);
  expect(stopBody).toContain("emit(null)");
});

test("device header shows the stop button for control and returns to the list", async () => {
  const source = await Bun.file(new URL("../../../routes/device/[id]/+page.svelte", import.meta.url)).text();

  expect(source).toContain('import { canStopUsing } from "$lib/components/device/device-stop-using";');
  expect(source).toContain("{#if canStopUsing(presence)}");
  expect(source).toContain('$t("presence.stopUsing")');
  expect(source).toContain("disabled={stopping}");
  expect(source).toContain("bind:this={guard}");
  expect(source).toContain("await guard.stopUsing()");
  expect(source).toContain('goto("/")');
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
