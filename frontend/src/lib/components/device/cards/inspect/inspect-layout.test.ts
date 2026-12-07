// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import { INSPECT_LAYOUTS, nextInspectLayout, normalizeInspectLayout } from "./inspect-layout";

test("stored inspect layouts outside the enum fall back to horizontal", () => {
  expect(INSPECT_LAYOUTS).toEqual(["horizontal", "vertical"]);
  expect(normalizeInspectLayout("horizontal")).toBe("horizontal");
  expect(normalizeInspectLayout("vertical")).toBe("vertical");
  expect(normalizeInspectLayout("diagonal")).toBe("horizontal");
  expect(normalizeInspectLayout(null)).toBe("horizontal");
  expect(normalizeInspectLayout(undefined)).toBe("horizontal");
});

test("toggling alternates between the two layouts", () => {
  expect(nextInspectLayout("horizontal")).toBe("vertical");
  expect(nextInspectLayout("vertical")).toBe("horizontal");
  expect(nextInspectLayout("diagonal")).toBe("vertical");
});
