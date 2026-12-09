// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { afterEach, expect, test } from "bun:test";
import {
  clampPluginHeight,
  isOfficialPlugin,
  matchesPluginFilter,
  PLUGIN_DEFAULT_HEIGHT,
  PLUGIN_MAX_HEIGHT_RATIO,
  pluginBadge,
  pluginCardHeight,
  pluginMaxHeight,
  pluginReportedHeight,
  pluginSourceKey,
} from "./plugin";

const globals = globalThis as { window?: unknown };

afterEach(() => {
  delete globals.window;
});

function viewport(screenHeight, windowHeight) {
  globals.window = { screen: { height: screenHeight }, innerHeight: windowHeight };
}

test("the cap is half of the available height", () => {
  expect(PLUGIN_MAX_HEIGHT_RATIO).toBe(0.5);
  expect(pluginMaxHeight(1440)).toBe(720);
  expect(pluginMaxHeight(1080)).toBe(540);
  expect(pluginMaxHeight(1081)).toBe(541);
});

// A tall monitor with a short browser window must not allow a half-monitor card:
// the window is what the user can see without scrolling the page.
test("the cap follows the smaller of the display and the window", () => {
  viewport(1440, 600);
  expect(pluginMaxHeight()).toBe(300);

  viewport(720, 1440);
  expect(pluginMaxHeight()).toBe(360);

  globals.window = { innerHeight: 900 };
  expect(pluginMaxHeight()).toBe(450);

  globals.window = { screen: { height: 1440 } };
  expect(pluginMaxHeight()).toBe(720);
});

// The host no longer measures content: a plugin that calls $u.setHeight owns
// the card height and may shrink it as well as grow it.
test("the reported height overrides the declared manifest height", () => {
  expect(pluginCardHeight(400, 116)).toBe(116);
  expect(pluginCardHeight(400, 800)).toBe(800);
});

test("the declared manifest height is used until the plugin reports one", () => {
  expect(pluginCardHeight(400, 0)).toBe(400);
  expect(pluginCardHeight(400, Number.NaN)).toBe(400);
  expect(pluginCardHeight(400, -1)).toBe(400);
});

test("without either height the default is used", () => {
  expect(pluginCardHeight(0, 0)).toBe(PLUGIN_DEFAULT_HEIGHT);
  expect(pluginCardHeight(Number.NaN, Number.NaN)).toBe(PLUGIN_DEFAULT_HEIGHT);
  expect(pluginCardHeight(-10, -1)).toBe(PLUGIN_DEFAULT_HEIGHT);
});

// Theme/device changes rebuild the iframe src. A height reported by the old
// document must not keep the reloaded document at that size.
test("a reported height only applies to the iframe src that reported it", () => {
  expect(pluginReportedHeight({ src: "plugin?theme=light", height: 420 }, "plugin?theme=light")).toBe(420);
  expect(pluginReportedHeight({ src: "plugin?theme=light", height: 420 }, "plugin?theme=dark")).toBe(0);
  expect(pluginReportedHeight({ src: "", height: 0 }, "plugin?theme=light")).toBe(0);
});

test("the cap still wins over a declared height", () => {
  expect(clampPluginHeight(pluginCardHeight(400, 2000), 720)).toBe(720);
  expect(clampPluginHeight(pluginCardHeight(100, 100), 720)).toBe(100);
});

test("heights below the cap are kept as reported", () => {
  expect(clampPluginHeight(200, 720)).toBe(200);
  expect(clampPluginHeight(720, 720)).toBe(720);
  expect(clampPluginHeight(199.6, 720)).toBe(200);
});

test("heights above the cap are clamped", () => {
  expect(clampPluginHeight(3000, 720)).toBe(720);
});

// The helper is defensive: an unset height must not jump to the cap, so a
// caller that bypasses pluginCardHeight still gets a hidden iframe, not a huge
// empty card.
test("an unset height stays 0 instead of jumping to the cap", () => {
  expect(clampPluginHeight(0, 720)).toBe(0);
  expect(clampPluginHeight(-10, 720)).toBe(0);
  expect(clampPluginHeight(Number.NaN, 720)).toBe(0);
  expect(clampPluginHeight(Number.POSITIVE_INFINITY, 720)).toBe(0);
});

// A window without a measurable height (hidden, SSR) must not hide the card.
test("without a measurable viewport the reported height is kept", () => {
  expect(clampPluginHeight(120, 0)).toBe(120);
});

// After a plugin reported a height past the cap it must be able to report a
// smaller one; the host should not keep the capped height.
test("a plugin that shrank after being capped returns to its reported height", () => {
  expect(clampPluginHeight(1200, 720)).toBe(720);
  expect(clampPluginHeight(100, 720)).toBe(100);
});

test("the default cap comes from the viewport", () => {
  viewport(1440, 1000);
  expect(pluginMaxHeight()).toBe(500);
  expect(clampPluginHeight(999999)).toBe(500);
});

test("official status comes from the package signature, not the id", () => {
  expect(isOfficialPlugin({ signature: "valid" })).toBe(true);
  expect(isOfficialPlugin({ signature: "unsigned" })).toBe(false);
  expect(isOfficialPlugin({ signature: "invalid" })).toBe(false);
  expect(isOfficialPlugin({ signature: "unknown_key" })).toBe(false);
  expect(isOfficialPlugin({})).toBe(false);
});

test("filters separate official, third-party and builtin plugins", () => {
  const official = { id: "a", signature: "valid", builtin: false };
  const uploaded = { id: "b", signature: "unsigned", builtin: false };
  const builtin = { id: "c", signature: "unsigned", builtin: true };

  expect(matchesPluginFilter(official, "all")).toBe(true);
  expect(matchesPluginFilter(official, "official")).toBe(true);
  expect(matchesPluginFilter(official, "third-party")).toBe(false);

  expect(matchesPluginFilter(uploaded, "official")).toBe(false);
  expect(matchesPluginFilter(uploaded, "third-party")).toBe(true);

  expect(matchesPluginFilter(builtin, "official")).toBe(false);
  expect(matchesPluginFilter(builtin, "third-party")).toBe(false);
});

test("badge prefers builtin, then signature validity", () => {
  expect(pluginBadge({ builtin: true, signature: "valid" })).toBe("builtin");
  expect(pluginBadge({ builtin: false, signature: "valid" })).toBe("official");
  expect(pluginBadge({ builtin: false, signature: "invalid" })).toBe("signatureInvalid");
  expect(pluginBadge({ builtin: false, signature: "unsigned" })).toBe("thirdParty");
  expect(pluginBadge({ builtin: false })).toBe("thirdParty");
});

test("source labels distinguish market installs from user imports", () => {
  expect(pluginSourceKey("market")).toBe("plugin.sourceMarket");
  expect(pluginSourceKey("user")).toBe("plugin.sourceUser");
  expect(pluginSourceKey("builtin")).toBe(null);
  expect(pluginSourceKey(undefined)).toBe(null);
});
