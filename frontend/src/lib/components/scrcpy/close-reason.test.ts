// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import { ScrcpyCloseReason, closeReasonI18nKey } from "./close-reason";

// The server sends stable tokens for the failures it knows about; the overlay
// must translate them instead of showing an English adb message in the page.
test("known close reasons map to i18n keys", () => {
  expect(closeReasonI18nKey(ScrcpyCloseReason.DeviceOffline)).toBe(
    "screen.status.closeReason.deviceOffline",
  );
  expect(closeReasonI18nKey(ScrcpyCloseReason.DeviceUnauthorized)).toBe(
    "screen.status.closeReason.deviceUnauthorized",
  );
  expect(closeReasonI18nKey(ScrcpyCloseReason.DeviceMissing)).toBe(
    "screen.status.closeReason.deviceMissing",
  );
});

test("an unknown close reason is shown verbatim", () => {
  expect(closeReasonI18nKey("failed to open scrcpy server jar")).toBeUndefined();
  expect(closeReasonI18nKey("")).toBeUndefined();
});
