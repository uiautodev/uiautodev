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

test("DeviceGuard no longer exposes a manual stop action", async () => {
  const source = await Bun.file(new URL("./DeviceGuard.svelte", import.meta.url)).text();

  expect(source).not.toContain("stopUsing");
  expect(source).not.toContain("device-stop-using");
  expect(source).toContain("acquireDeviceSession");
  expect(source).toContain("connectSessionEvents");
  expect(source).toContain("deviceSessions.set(");
});

test("device header no longer shows a stop button", async () => {
  const source = await Bun.file(new URL("../../../routes/device/[id]/+page.svelte", import.meta.url)).text();

  expect(source).not.toContain("device-stop-using");
  expect(source).not.toContain("presence.stopUsing");
  expect(source).not.toContain("guard.stopUsing");
  expect(source).toContain("PresenceBadge");
});

test("device list offers stop for own control occupancy and clears the row", async () => {
  const source = await Bun.file(new URL("../../../routes/+page.svelte", import.meta.url)).text();

  expect(source).toContain('import { canStopUsing } from "$lib/components/device/device-stop-using";');
  expect(source).toContain("{#if canStopUsing(device.occupancy)}");
  expect(source).toContain("onclick={() => stopUsingDevice(device)}");
  expect(source).toContain("disabled={stoppingIds[device.id]}");
  expect(source).toContain('$t("presence.stopUsing")');
  expect(source).toContain("const sessionId = device.occupancy?.session_id;");
  expect(source).toContain("await deleteDeviceSession(device.id, sessionId);");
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
