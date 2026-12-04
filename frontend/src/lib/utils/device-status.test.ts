// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import type { APIDevice } from "$lib/api/schemas";
import { isDeviceAvailable } from "./device-status";

function device(overrides: Partial<APIDevice>): APIDevice {
  return {
    platform: "android",
    id: "a-1",
    props: { serial: "1" },
    disabled: false,
    ...overrides,
  };
}

test("a connected local device is available", () => {
  expect(isDeviceAvailable(device({}))).toBe(true);
});

test("a disabled device is unavailable", () => {
  expect(isDeviceAvailable(device({ disabled: true }))).toBe(false);
});

test("a remote device is available only while its slave is online", () => {
  expect(isDeviceAvailable(device({ remote: true, slave_online: true }))).toBe(true);
  expect(isDeviceAvailable(device({ remote: true, slave_online: false }))).toBe(false);
  expect(isDeviceAvailable(device({ remote: true }))).toBe(false);
});
