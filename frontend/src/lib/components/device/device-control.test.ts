// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import type { Occupancy } from "$lib/api/schemas";
import { deviceControlAction, deviceControlLabelKey } from "./device-control";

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

// Free and own devices are the normal case: the list offers control.
test("free, own and shared devices stay controllable", () => {
  expect(deviceControlAction(undefined)).toBe("control");
  expect(deviceControlAction(occupancy({ state: "free" }))).toBe("control");
  expect(deviceControlAction(occupancy({ state: "mine", in_use: true, mine: true }))).toBe("control");
  expect(deviceControlAction(occupancy({ state: "shared", in_use: true, mine: true }))).toBe("control");
});

// The issue screenshot showed an active "control" button while another user
// held the device. Without takeover permission the list must not offer it.
test("a device controlled by someone else without takeover is unavailable", () => {
  expect(deviceControlAction(occupancy({ state: "busy", in_use: true, can_takeover: false }))).toBe("unavailable");
  expect(deviceControlAction(occupancy({ state: "readonly", in_use: true, can_takeover: false }))).toBe("unavailable");
});

// With takeover allowed the button must say so before the user opens the device.
test("takeover permission turns the action into takeover", () => {
  expect(deviceControlAction(occupancy({ state: "busy", in_use: true, can_takeover: true }))).toBe("takeover");
  expect(deviceControlAction(occupancy({ state: "readonly", in_use: true, can_takeover: true }))).toBe("takeover");
});

// Observers alone on a device do not hold control, so the caller may upgrade.
test("observing a device nobody controls is still controllable", () => {
  expect(deviceControlAction(occupancy({ state: "readonly", in_use: false, can_takeover: false }))).toBe("control");
});

// A disabled "control" button gave no reason on the list; label the action
// "unavailable" (not the occupancy column's "in use") and keep control/takeover
// labels for the other states.
test("each action has a label that explains the list button", () => {
  expect(deviceControlLabelKey("control")).toBe("home.control");
  expect(deviceControlLabelKey("takeover")).toBe("presence.takeover");
  expect(deviceControlLabelKey("unavailable")).toBe("presence.controlUnavailableLabel");
});

// "Take over" in the list only opens the device page: preempting someone must
// stay an explicit confirmation in the occupancy dialog, not a single click on
// a shared list, and the intent must not live in a refreshable URL.
test("the takeover action still goes through the busy confirmation", async () => {
  const list = await Bun.file(new URL("../../../routes/+page.svelte", import.meta.url)).text();
  expect(list).toContain("href={`/device/${device.id}`}");
  expect(list).not.toContain("takeover=1");
  // The takeover branch keeps its icon, dedicated hint and availability guard.
  expect(list).toContain('{#if controlAction === "takeover"}');
  expect(list).toContain("presence.takeoverHint");
  expect(list).toContain("disabled={!isDeviceAvailable(device)}");
  // Unavailable keeps the focusable reason wrapper with a non-interactive label.
  expect(list).toContain('controlAction === "unavailable"');
  expect(list).toContain('aria-label={$t("presence.controlUnavailable")}');
  expect(list).not.toContain('aria-label={$t("presence.state.busy")}');

  const page = await Bun.file(new URL("../../../routes/device/[id]/+page.svelte", import.meta.url)).text();
  expect(page).not.toContain("initialTakeover");

  const guard = await Bun.file(new URL("./DeviceGuard.svelte", import.meta.url)).text();
  expect(guard).not.toContain("initialTakeover");
});
