// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

// Exercise the real resize reporter that is injected into every plugin iframe,
// because the host only sees the numbers it posts: a runtime that reports the
// iframe viewport instead of the content height turns the height cap into a
// one-way ratchet.
const runtime = await Bun.file(new URL("../../../webserver/plugin_runtime.js", import.meta.url)).text();

function mountRuntime({ body, html, viewport, marginTop = 0, marginBottom = 0 }) {
  const heights = [];
  let notify;

  // The browser floors documentElement.scrollHeight at the iframe viewport and
  // lays out the body inside it; tests update both to mimic a real reflow.
  const layout = { body, html, viewport };
  const documentStub = {
    body: {
      get scrollHeight() {
        return layout.body;
      },
    },
    documentElement: {
      get scrollHeight() {
        return layout.html;
      },
      get clientHeight() {
        return layout.viewport;
      },
      classList: { toggle() {} },
    },
  };
  const windowStub = {
    addEventListener() {},
    location: { search: "", href: "http://localhost/plugin/", origin: "http://localhost" },
  };
  const parentStub = {
    postMessage(message) {
      if (message?.type === "plugin-resize") heights.push(message.height);
    },
  };
  class ResizeObserverStub {
    constructor(callback) {
      notify = callback;
    }
    observe() {}
  }
  const getComputedStyleStub = () => ({
    marginTop: `${marginTop}px`,
    marginBottom: `${marginBottom}px`,
  });

  new Function("window", "document", "parent", "ResizeObserver", "requestAnimationFrame", "getComputedStyle", runtime)(
    windowStub,
    documentStub,
    parentStub,
    ResizeObserverStub,
    (callback) => callback(),
    getComputedStyleStub,
  );

  return {
    heights,
    reflow(next) {
      Object.assign(layout, next);
      notify?.();
    },
  };
}

// The host starts a card iframe at 0px regardless of the cap, so the first
// report has to come from the content, not from the (empty) viewport.
test("an unmeasured iframe reports the content height", () => {
  const plugin = mountRuntime({ body: 120, html: 120, viewport: 0 });
  expect(plugin.heights).toEqual([120]);
});

test("content taller than the cap is reported unclamped", () => {
  const plugin = mountRuntime({ body: 1200, html: 1200, viewport: 720 });
  expect(plugin.heights).toEqual([1200]);
});

// documentElement.scrollHeight never drops below the iframe viewport, so a
// capped iframe keeps reporting 720 after its content shrinks to 100 and the
// card can never shrink back.
test("content shrinking inside a capped iframe is reported again", () => {
  const plugin = mountRuntime({ body: 1200, html: 1200, viewport: 720 });
  plugin.reflow({ body: 100, html: 720, viewport: 720 });
  expect(plugin.heights).toEqual([1200, 100]);
});

test("body margins count towards the content height", () => {
  // A 0px iframe still floors the document at the body margin box (120 + 16).
  const plugin = mountRuntime({ body: 120, html: 136, viewport: 0, marginTop: 8, marginBottom: 8 });
  expect(plugin.heights).toEqual([136]);

  // Once the iframe is 136px tall the same measurement must not grow further.
  plugin.reflow({ body: 120, html: 136, viewport: 136 });
  expect(plugin.heights).toEqual([136]);
});

test("a body that fills the iframe does not grow by its margins", () => {
  // height: 100% plus the default body margin would otherwise report 736 in a
  // 720px iframe and keep growing on every resize.
  const plugin = mountRuntime({ body: 720, html: 720, viewport: 720, marginTop: 8, marginBottom: 8 });
  expect(plugin.heights).toEqual([720]);
});
