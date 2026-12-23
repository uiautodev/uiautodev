// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import {
  LOCATION_PRESETS,
  parseLocationCoordinate,
  supportsDeviceLocation,
  supportsLocationClear,
} from "./location-support";

test("all iOS device kinds support location", () => {
  expect(supportsDeviceLocation("ios", "i-00008110-000A1C2E0A88801E", {})).toBe(true);
  expect(supportsDeviceLocation("ios", "i-18D3CC49-93D4-404A-9213-2B3799F38DF0", { simulator: true })).toBe(true);
  expect(supportsDeviceLocation("ios", "i-0000FE01-9F706D2A0802C953", { vphone: true })).toBe(true);
});

test("Android emulators support location", () => {
  expect(supportsDeviceLocation("android", "a-emulator-5554", {})).toBe(true);
  expect(supportsDeviceLocation("android", "a-abc", { serial: "emulator-5556" })).toBe(true);
  expect(supportsDeviceLocation("android", "a-abc", { emulator: true })).toBe(true);
  expect(supportsDeviceLocation("android", "r-7f3a9c21-a-emulator-5554", {})).toBe(true);
});

test("MYT cloud phones support setting location but not clearing it", () => {
  expect(supportsDeviceLocation("myt", "m-192.168.10.200:cloud1", {})).toBe(true);
  expect(supportsDeviceLocation("android", "m-192.168.10.200:cloud1", {}, "myt")).toBe(true);
  expect(supportsLocationClear("myt")).toBe(false);
  expect(supportsLocationClear("android", "myt")).toBe(false);
  expect(supportsLocationClear("android")).toBe(false);
  expect(supportsLocationClear("ios")).toBe(true);
});

test("physical Android devices and other platforms do not support location", () => {
  expect(supportsDeviceLocation("android", "a-R58M12345", { serial: "R58M12345" })).toBe(false);
  expect(supportsDeviceLocation("harmony", "h-123", {})).toBe(false);
  expect(supportsDeviceLocation("demo", "d-demo", {})).toBe(false);
});

test("location presets cover the six common countries", () => {
  expect(LOCATION_PRESETS.map((preset) => preset.id)).toEqual([
    "brazil",
    "mexico",
    "usa",
    "china",
    "australia",
    "uk",
  ]);
  for (const preset of LOCATION_PRESETS) {
    expect(preset.labelKey).toStartWith("device.location.presets.");
    expect(parseLocationCoordinate(preset.latitude, -90, 90)).not.toBeNull();
    expect(parseLocationCoordinate(preset.longitude, -180, 180)).not.toBeNull();
  }
});

test("location inputs accept strings and numbers within range", () => {
  expect(parseLocationCoordinate("31.2304", -90, 90)).toBe(31.2304);
  expect(parseLocationCoordinate(121.4737, -180, 180)).toBe(121.4737);
  expect(parseLocationCoordinate("-33.8688", -90, 90)).toBe(-33.8688);
  expect(parseLocationCoordinate("", -90, 90)).toBeNull();
  expect(parseLocationCoordinate("91", -90, 90)).toBeNull();
  expect(parseLocationCoordinate(180.1, -180, 180)).toBeNull();
  expect(parseLocationCoordinate("abc", -90, 90)).toBeNull();
});
