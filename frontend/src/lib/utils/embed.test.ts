// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import { accessModeFor, parseEmbedParams } from "./embed";

test("embed defaults to android in read-only mode", () => {
  expect(parseEmbedParams(new URLSearchParams())).toEqual({
    platform: "android",
    mode: "readonly",
    accessMode: "readonly",
  });
});

test("every supported platform is accepted", () => {
  for (const platform of ["android", "ios", "harmony", "demo"]) {
    expect(parseEmbedParams(new URLSearchParams(`platform=${platform}`)).platform).toBe(platform);
  }
});

test("mode=control grants control, mode=readonly is read-only", () => {
  expect(parseEmbedParams(new URLSearchParams("mode=control")).accessMode).toBe("control");
  expect(parseEmbedParams(new URLSearchParams("mode=readonly")).accessMode).toBe("readonly");
});

// A misspelled value must never widen the permission: an unknown mode falls
// back to read-only as well.
test("unknown platform and mode values fall back to the safe defaults", () => {
  const params = parseEmbedParams(new URLSearchParams("platform=windows&mode=observe"));
  expect(params.platform).toBe("android");
  expect(params.mode).toBe("readonly");
  expect(params.accessMode).toBe("readonly");
});

test("accessModeFor maps the embed mode to a presence access level", () => {
  expect(accessModeFor("readonly")).toBe("readonly");
  expect(accessModeFor("control")).toBe("control");
});
