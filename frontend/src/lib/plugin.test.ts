// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

// The helpers read the monitor height from `window`, which only exists in the
// browser that renders the plugin.
globalThis.window = { screen: { height: 1440 } };

const { clampPluginHeight, PLUGIN_MAX_HEIGHT_RATIO, pluginMaxHeight } = await import("./plugin");

test("card plugins take at most half of the monitor height", () => {
  expect(PLUGIN_MAX_HEIGHT_RATIO).toBe(0.5);
  expect(pluginMaxHeight(1440)).toBe(720);
  expect(pluginMaxHeight(1080)).toBe(540);
  expect(pluginMaxHeight(1081)).toBe(541);
});

test("heights below the cap are kept as reported", () => {
  expect(clampPluginHeight(200, 720)).toBe(200);
  expect(clampPluginHeight(720, 720)).toBe(720);
  expect(clampPluginHeight(199.6, 720)).toBe(200);
});

test("heights above the cap are clamped", () => {
  expect(clampPluginHeight(3000, 720)).toBe(720);
});

test("an unset height falls back to the cap instead of collapsing", () => {
  expect(clampPluginHeight(0, 720)).toBe(720);
  expect(clampPluginHeight(-10, 720)).toBe(720);
  expect(clampPluginHeight(Number.NaN, 720)).toBe(720);
  expect(clampPluginHeight(Number.POSITIVE_INFINITY, 720)).toBe(720);
});

test("the default cap comes from the monitor height", () => {
  expect(pluginMaxHeight()).toBe(720);
  expect(clampPluginHeight(999999)).toBe(720);
});
