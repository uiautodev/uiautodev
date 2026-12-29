// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import { relativeOnlineParts } from "./relative-time.js";

const now = Date.parse("2026-12-24T12:00:00Z");

test("relativeOnlineParts picks the largest whole elapsed unit", () => {
  expect(relativeOnlineParts("", now)).toEqual({ unit: "never", count: 0 });
  expect(relativeOnlineParts("not-a-date", now)).toBeNull();
  expect(relativeOnlineParts("0001-01-01T00:00:00Z", now)).toEqual({ unit: "never", count: 0 });
  expect(relativeOnlineParts("2026-12-24T11:59:30Z", now)).toEqual({ unit: "now", count: 0 });
  expect(relativeOnlineParts("2026-12-24T11:55:00Z", now)).toEqual({ unit: "minutes", count: 5 });
  expect(relativeOnlineParts("2026-12-24T09:00:00Z", now)).toEqual({ unit: "hours", count: 3 });
  expect(relativeOnlineParts("2026-12-22T12:00:00Z", now)).toEqual({ unit: "days", count: 2 });
  expect(relativeOnlineParts("2026-10-24T12:00:00Z", now)).toEqual({ unit: "months", count: 2 });
  expect(relativeOnlineParts("2025-12-23T12:00:00Z", now)).toEqual({ unit: "years", count: 1 });
});
