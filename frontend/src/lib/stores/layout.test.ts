// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import { LAYOUTS, nextLayoutDirection, normalizeLayoutDirection } from "./layout";

test("stored layouts outside the enum fall back to horizontal", () => {
  expect(LAYOUTS).toEqual(["horizontal", "vertical"]);
  expect(normalizeLayoutDirection("horizontal")).toBe("horizontal");
  expect(normalizeLayoutDirection("vertical")).toBe("vertical");
  expect(normalizeLayoutDirection("diagonal")).toBe("horizontal");
  expect(normalizeLayoutDirection(null)).toBe("horizontal");
  expect(normalizeLayoutDirection(undefined)).toBe("horizontal");
});

test("toggling alternates between the two layouts", () => {
  expect(nextLayoutDirection("horizontal")).toBe("vertical");
  expect(nextLayoutDirection("vertical")).toBe("horizontal");
  expect(nextLayoutDirection("diagonal")).toBe("vertical");
});
