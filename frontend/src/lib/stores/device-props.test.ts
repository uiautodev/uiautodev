// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import {
  DEVICE_PROPS_EPHEMERAL_TTL_MS,
  DEVICE_PROPS_PHYSICAL_TTL_MS,
  devicePropsTTL,
  isDevicePropsValid,
  mergeDeviceProps,
} from "./device-props";

test("devicePropsTTL expires reused serials sooner", () => {
  expect(devicePropsTTL("R5CT12345")).toBe(DEVICE_PROPS_PHYSICAL_TTL_MS);
  expect(devicePropsTTL("emulator-5554")).toBe(DEVICE_PROPS_EPHEMERAL_TTL_MS);
  expect(devicePropsTTL("192.168.1.5:5555")).toBe(DEVICE_PROPS_EPHEMERAL_TTL_MS);
});

test("isDevicePropsValid honours the expiry", () => {
  const entry = { props: { model: "Pixel" }, expiresAt: 1000 };
  expect(isDevicePropsValid(entry, 999)).toBe(true);
  expect(isDevicePropsValid(entry, 1000)).toBe(false);
  expect(isDevicePropsValid(undefined, 0)).toBe(false);
});

test("mergeDeviceProps keeps the list props and applies the cached ones", () => {
  const listProps = { serial: "one" };
  expect(mergeDeviceProps(listProps, { props: { model: "Pixel" }, expiresAt: 0 })).toEqual({
    serial: "one",
    model: "Pixel",
  });
  // Without a cache entry the list props are returned untouched.
  expect(mergeDeviceProps(listProps, undefined)).toBe(listProps);
});
