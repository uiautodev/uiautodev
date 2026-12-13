// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { afterEach, beforeEach, expect, test } from "bun:test";
import { isWebCodecsUsable, resetWebCodecsUsableCache } from "./webcodecs";

const original = globalThis.VideoDecoder;

beforeEach(() => {
  resetWebCodecsUsableCache();
});

afterEach(() => {
  resetWebCodecsUsableCache();
  if (original === undefined) {
    delete globalThis.VideoDecoder;
  } else {
    globalThis.VideoDecoder = original;
  }
});

// The library only checks that the global exists. A webview can expose it while
// the constructor still refuses to create a decoder, and picking that path would
// make every connection attempt fail in the same way.
test("a missing VideoDecoder is not usable", () => {
  delete globalThis.VideoDecoder;
  expect(isWebCodecsUsable()).toBe(false);
});

test("a throwing VideoDecoder constructor is not usable", () => {
  globalThis.VideoDecoder = class {
    constructor() {
      throw new Error("not available in this context");
    }
  };
  expect(isWebCodecsUsable()).toBe(false);
});

test("a constructible VideoDecoder is usable", () => {
  let closed = false;
  globalThis.VideoDecoder = class {
    close() {
      closed = true;
    }
  };
  expect(isWebCodecsUsable()).toBe(true);
  expect(closed).toBe(true);
});

// The encoder parameters and the decoder are chosen from separate calls, so the
// probe must not return a different answer between them.
test("the probe result is cached", () => {
  globalThis.VideoDecoder = class {
    close() {}
  };
  expect(isWebCodecsUsable()).toBe(true);

  globalThis.VideoDecoder = class {
    constructor() {
      throw new Error("GPU process lost");
    }
  };
  expect(isWebCodecsUsable()).toBe(true);
});
