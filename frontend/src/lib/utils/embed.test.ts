// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import { accessModeFor, parseEmbedParams } from "./embed";

test("embed defaults to read-only mode", () => {
  expect(parseEmbedParams(new URLSearchParams())).toEqual({
    mode: "readonly",
    accessMode: "readonly",
  });
});

test("mode=control grants control, mode=readonly is read-only", () => {
  expect(parseEmbedParams(new URLSearchParams("mode=control")).accessMode).toBe("control");
  expect(parseEmbedParams(new URLSearchParams("mode=readonly")).accessMode).toBe("readonly");
});

// A misspelled value must never widen the permission: an unknown mode falls
// back to read-only as well.
test("an unknown mode falls back to the safe default", () => {
  const params = parseEmbedParams(new URLSearchParams("mode=observe"));
  expect(params.mode).toBe("readonly");
  expect(params.accessMode).toBe("readonly");
});

test("accessModeFor maps the embed mode to a presence access level", () => {
  expect(accessModeFor("readonly")).toBe("readonly");
  expect(accessModeFor("control")).toBe("control");
});
