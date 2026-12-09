// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

// Exercise the real runtime that is injected into every plugin iframe. The host
// no longer measures content: a card only changes height when the plugin calls
// $u.setHeight, so the runtime must not post anything on its own.
const runtime = await Bun.file(new URL("../../../webserver/plugin_runtime.js", import.meta.url)).text();

function mountRuntime() {
  const heights = [];
  const windowStub = {
    addEventListener() {},
    location: { search: "", href: "http://localhost/plugin/", origin: "http://localhost" },
  };
  const documentStub = {
    documentElement: { classList: { toggle() {} } },
  };
  const parentStub = {
    postMessage(message) {
      if (message?.type === "plugin-resize") heights.push(message.height);
    },
  };

  // No ResizeObserver is provided: touching one would throw and fail the mount,
  // which is exactly the regression we want to catch.
  new Function("window", "document", "parent", runtime)(windowStub, documentStub, parentStub);

  return { api: windowStub.$u, heights };
}

test("the runtime reports nothing until the plugin declares a height", () => {
  const { heights } = mountRuntime();
  expect(heights).toEqual([]);
});

test("setHeight reports the declared height", () => {
  const { api, heights } = mountRuntime();
  api.setHeight(420);
  expect(heights).toEqual([420]);
});

// Content that grows or shrinks is the plugin's concern: each call replaces the
// previous height instead of the host measuring the document.
test("setHeight reports every change", () => {
  const { api, heights } = mountRuntime();
  api.setHeight(420);
  api.setHeight(180);
  expect(heights).toEqual([420, 180]);
});

test("setHeight rounds fractional heights up to whole pixels", () => {
  const { api, heights } = mountRuntime();
  api.setHeight(420.2);
  expect(heights).toEqual([421]);
});

test("setHeight rejects invalid values without reporting", () => {
  const { api, heights } = mountRuntime();
  for (const value of [0, -1, Number.NaN, Number.POSITIVE_INFINITY, "420"]) {
    expect(() => api.setHeight(value)).toThrow(TypeError);
  }
  expect(heights).toEqual([]);
});
