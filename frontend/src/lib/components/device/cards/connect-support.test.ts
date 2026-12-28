// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import { connectCommand, iosMajorVersion, supportsDeviceConnect } from "./connect-support";

test("adb endpoints become an adb connect command", () => {
  expect(connectCommand({ transport: "adb", endpoint: "127.0.0.1:5037" })).toBe("adb connect 127.0.0.1:5037");
  expect(connectCommand(null)).toBe("");
});

test("WDA and devicekit endpoints are shown as the address to use", () => {
  expect(connectCommand({ transport: "wda", endpoint: "192.168.1.50:8100" })).toBe("192.168.1.50:8100");
  expect(connectCommand({ transport: "devicekit", endpoint: "127.0.0.1:9100" })).toBe("127.0.0.1:9100");
});

test("android and myt always support the connect endpoint", () => {
  expect(supportsDeviceConnect("android", "emulator")).toBe(true);
  expect(supportsDeviceConnect("myt", "myt")).toBe(true);
});

test("iOS supports the connect endpoint except vphone and native-control devices", () => {
  expect(supportsDeviceConnect("ios", "simulator", { os_version: "18.2" })).toBe(true);
  expect(supportsDeviceConnect("ios", "physical", { os_version: "16.7" })).toBe(true);
  expect(supportsDeviceConnect("ios", "physical", { os_version: "26.6.2" })).toBe(true);
  expect(supportsDeviceConnect("ios", "vphone", { os_version: "17.0" })).toBe(false);
  expect(supportsDeviceConnect("ios", "physical", { os_version: "27.0" })).toBe(false);
});

test("other platforms do not support the connect endpoint", () => {
  expect(supportsDeviceConnect("harmony", "physical")).toBe(false);
  expect(supportsDeviceConnect("demo", "demo")).toBe(false);
});

test("the iOS major version parser ignores unknown and empty values", () => {
  expect(iosMajorVersion("27.0")).toBe(27);
  expect(iosMajorVersion("26.6.2")).toBe(26);
  expect(iosMajorVersion("")).toBe(0);
  expect(iosMajorVersion(undefined)).toBe(0);
  expect(iosMajorVersion("beta")).toBe(0);
});
