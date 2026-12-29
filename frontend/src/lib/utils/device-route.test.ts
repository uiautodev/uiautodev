// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import { isSessionId, isSessionRoute } from "./device-route";

test("session routes are the device page and its embed variant", () => {
  expect(isSessionRoute("/device/[id]", "s-abc")).toBe(true);
  expect(isSessionRoute("/device/[id]/embed", "s-abc")).toBe(true);
  expect(isSessionRoute("/device/[id]", "a-emulator-5554")).toBe(false);
  expect(isSessionRoute("/device/[id]/embed", "a-emulator-5554")).toBe(false);
  expect(isSessionRoute("/", "s-abc")).toBe(false);
  expect(isSessionRoute("/device/[id]", undefined)).toBe(false);
  expect(isSessionRoute(undefined, "s-abc")).toBe(false);
});

test("session ids keep the s- prefix", () => {
  expect(isSessionId("s-abc")).toBe(true);
  expect(isSessionId("a-emulator-5554")).toBe(false);
});
