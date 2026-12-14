// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import type { Occupancy } from "$lib/api/schemas";
import { deviceControlAction } from "./device-control";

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
  expect(deviceControlAction(occupancy({ state: "busy", in_use: true, can_takeover: false }))).toBe(
    "unavailable",
  );
  expect(
    deviceControlAction(occupancy({ state: "readonly", in_use: true, can_takeover: false })),
  ).toBe("unavailable");
});

// With takeover allowed the button must say so before the user opens the device.
test("takeover permission turns the action into takeover", () => {
  expect(deviceControlAction(occupancy({ state: "busy", in_use: true, can_takeover: true }))).toBe(
    "takeover",
  );
  expect(
    deviceControlAction(occupancy({ state: "readonly", in_use: true, can_takeover: true })),
  ).toBe("takeover");
});

// Observers alone on a device do not hold control, so the caller may upgrade.
test("observing a device nobody controls is still controllable", () => {
  expect(
    deviceControlAction(occupancy({ state: "readonly", in_use: false, can_takeover: false })),
  ).toBe("control");
});
