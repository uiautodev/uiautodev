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

// "Take over" in the list links to the legacy device page; the server 307
// acquires a session by default and busy devices show the takeover dialog.
test("the takeover action links to the legacy device address with 307 flow", async () => {
  const list = await Bun.file(new URL("../../../routes/+page.svelte", import.meta.url)).text();
  expect(list).toContain("href={`/device/${encodeURIComponent(device.id)}`}");
  expect(list).toContain('target="_blank"');
  expect(list).toContain("window.open(");
  expect(list).toContain("openDeviceTab(event, device)");
  expect(list).not.toContain("takeover=1");
  expect(list).toContain('{#if controlAction === "takeover"}');
  expect(list).toContain("presence.takeoverHint");
  expect(list).toContain("disabled={!isDeviceAvailable(device)}");
  expect(list).toContain('controlAction === "unavailable"');
  expect(list).toContain('aria-label={$t("presence.controlUnavailable")}');
  expect(list).not.toContain('aria-label={$t("presence.state.busy")}');
});

// Wails webviews ignore window.open, so the desktop app must navigate the
// current window while browsers keep opening a new tab.
test("the device action navigates in place inside the desktop webview", async () => {
  const list = await Bun.file(new URL("../../../routes/+page.svelte", import.meta.url)).text();
  expect(list).toContain('import { isWailsEnv } from "$lib/wails-env";');
  expect(list).toContain("if (isWailsEnv())");
  expect(list).toContain("window.location.href = url;");
});
