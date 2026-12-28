// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import { deviceType, deviceTypeLabelKey } from "./device-type";

test("iOS distinguishes vphone, simulator and physical devices", () => {
  expect(deviceType("ios", { vphone: true })).toBe("vphone");
  expect(deviceType("ios", { simulator: true })).toBe("simulator");
  expect(deviceType("ios", { udid: "00008110-000A", serial: "00008110-000A" })).toBe("physical");
});

test("iOS prefers vphone when both flags are present", () => {
  expect(deviceType("ios", { vphone: true, simulator: true })).toBe("vphone");
});

test("iOS does not assume physical before props are loaded", () => {
  expect(deviceType("ios", { serial: "VPHONE-0001" })).toBeNull();
  expect(deviceType("ios", {})).toBeNull();
  expect(deviceType("ios", undefined)).toBeNull();
});

test("Android distinguishes emulator and physical devices", () => {
  expect(deviceType("android", { emulator: true })).toBe("emulator");
  expect(deviceType("android", { emulator: false })).toBe("physical");
});

test("Android detects emulators from the serial and device id", () => {
  expect(deviceType("android", { serial: "emulator-5554" })).toBe("emulator");
  expect(deviceType("android", { serial: "R58M123" }, "a-emulator-5556")).toBe("emulator");
});

test("Android cloudphones come from the reported device type", () => {
  expect(deviceType("android", { serial: "192.168.0.80:4673" }, "a-192.168.0.80:4673", "cloudphone")).toBe("cloudphone");
  // Without the reported type a slim list entry stays unknown instead of
  // claiming physical.
  expect(deviceType("android", { serial: "192.168.0.80:4673" })).toBeNull();
});

test("Android does not assume physical before props are loaded", () => {
  expect(deviceType("android", { serial: "R58M123" })).toBeNull();
  expect(deviceType("android", {})).toBeNull();
  expect(deviceType("android", undefined)).toBeNull();
});

test("demo devices keep the demo type", () => {
  expect(deviceType("demo", {})).toBe("demo");
});

test("MYT cloud phones have the myt device type", () => {
  expect(deviceType("myt", {})).toBe("myt");
  expect(deviceType("myt", { serial: "192.168.10.200:cloud1" })).toBe("myt");
  expect(deviceType("android", { serial: "cloud1" }, "m-192.168.10.200:cloud1")).toBe("myt");
  expect(deviceType("android", {}, "m-192.168.10.200:cloud1", "myt")).toBe("myt");
});

test("reported device_type takes precedence over derived type", () => {
  expect(deviceType("android", { emulator: true }, "a-1", "myt")).toBe("myt");
  expect(deviceType("ios", { vphone: true }, "i-1", "vphone")).toBe("vphone");
  expect(deviceType("android", { emulator: true }, "a-1", "bogus")).toBe("emulator");
});

test("platforms without subtype markers fall back to the platform name", () => {
  expect(deviceType("harmony", {})).toBeNull();
  expect(deviceType("unknown", {})).toBeNull();
  expect(deviceType(undefined, {})).toBeNull();
});

test("each device type maps to its i18n label key", () => {
  expect(deviceTypeLabelKey("vphone")).toBe("home.deviceType.vphone");
  expect(deviceTypeLabelKey("simulator")).toBe("home.deviceType.simulator");
  expect(deviceTypeLabelKey("emulator")).toBe("home.deviceType.emulator");
  expect(deviceTypeLabelKey("cloudphone")).toBe("home.deviceType.cloudphone");
  expect(deviceTypeLabelKey("physical")).toBe("home.deviceType.physical");
  expect(deviceTypeLabelKey("demo")).toBe("home.deviceType.demo");
  expect(deviceTypeLabelKey("myt")).toBe("home.deviceType.myt");
});
