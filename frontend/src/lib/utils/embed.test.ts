// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import { accessModeFor, embedIframeCode, embedPath, embedUrl, isEmbedPath, parseEmbedParams } from "./embed";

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

// The footer-free promise documented for the embed page lives in the layout and
// only shows up inside an iframe, so pin the route shape here.
test("isEmbedPath matches exactly the single-device embed route", () => {
  expect(isEmbedPath("/device/a-1/embed")).toBe(true);
  expect(isEmbedPath("/device/a-1/embed/")).toBe(true);
  expect(isEmbedPath("/device/a-1")).toBe(false);
  expect(isEmbedPath("/device/a-1/embed/extra")).toBe(false);
  expect(isEmbedPath("/devices/a-1/embed")).toBe(false);
  expect(isEmbedPath("/")).toBe(false);
});

test("isEmbedPath ignores the SvelteKit base path", () => {
  expect(isEmbedPath("/ui/device/a-1/embed", "/ui")).toBe(true);
  expect(isEmbedPath("/ui/device/a-1", "/ui")).toBe(false);
  expect(isEmbedPath("/device/a-1/embed", "/ui")).toBe(true);
});

test("embedPath builds the single-device route with an explicit mode", () => {
  expect(embedPath("a-1")).toBe("/device/a-1/embed?mode=readonly");
  expect(embedPath("a-1", "control")).toBe("/device/a-1/embed?mode=control");
  expect(embedPath("d-a b", "readonly")).toBe("/device/d-a%20b/embed?mode=readonly");
});

test("embedUrl keeps the origin and base path", () => {
  expect(embedUrl("https://uiauto.dev", "", "a-1", "readonly")).toBe(
    "https://uiauto.dev/device/a-1/embed?mode=readonly",
  );
  expect(embedUrl("https://uiauto.dev", "/ui", "a-1", "control")).toBe(
    "https://uiauto.dev/ui/device/a-1/embed?mode=control",
  );
});

test("embedIframeCode returns a pasteable iframe with the url", () => {
  const url = "https://uiauto.dev/device/a-1/embed?mode=readonly";
  const code = embedIframeCode(url);
  expect(code).toContain(`src="${url}"`);
  expect(code.startsWith("<iframe ")).toBe(true);
  expect(code).toContain("border: 0");
});
