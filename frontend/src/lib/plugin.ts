import type { Plugin, PluginSource } from "$lib/api/schemas.js";

export type PluginFilter = "all" | "official" | "third-party";

// The official badge is driven by the package signature, never by the install
// source or the plugin id. Manual uploads of an officially signed package stay
// official.
export function isOfficialPlugin(plugin: Pick<Plugin, "signature">): boolean {
  return plugin.signature === "valid";
}

export function matchesPluginFilter(plugin: Plugin, filter: PluginFilter): boolean {
  if (filter === "official") return isOfficialPlugin(plugin);
  if (filter === "third-party") return !isOfficialPlugin(plugin) && !plugin.builtin;
  return true;
}

export type PluginBadge = "builtin" | "official" | "signatureInvalid" | "thirdParty";

export function pluginBadge(plugin: Pick<Plugin, "signature" | "builtin">): PluginBadge {
  if (plugin.builtin) return "builtin";
  if (plugin.signature === "valid") return "official";
  if (plugin.signature === "invalid") return "signatureInvalid";
  return "thirdParty";
}

export function pluginSourceKey(source?: PluginSource): string | null {
  if (source === "market") return "plugin.sourceMarket";
  if (source === "user") return "plugin.sourceUser";
  return null;
}

// A card plugin that neither declares a height nor reports one still needs a
// sane size; 300px shows a useful slice without dominating the device page.
export const PLUGIN_DEFAULT_HEIGHT = 300;

// A card plugin may grow, but never beyond half of the space it actually lives
// in; taller content scrolls inside the iframe.
export const PLUGIN_MAX_HEIGHT_RATIO = 0.5;

// The tighter of the display and the app window bounds the card: on a tall
// monitor with a short browser window only the window keeps the card visible
// without scrolling the page.
export function pluginAvailableHeight(): number {
  if (typeof window === "undefined") return 0;
  const windowHeight = window.innerHeight;
  const screenHeight = window.screen?.height;
  const heights = [windowHeight, screenHeight].filter((height) => Number.isFinite(height) && height > 0);
  return heights.length > 0 ? Math.min(...heights) : 0;
}

export function pluginMaxHeight(availableHeight = pluginAvailableHeight()): number {
  return Math.round(availableHeight * PLUGIN_MAX_HEIGHT_RATIO);
}

// A reported height belongs to the iframe document that sent it. When the src
// changes the iframe reloads and the new document must report again; keeping
// the old value would leave the card at a height the new document never asked
// for.
export function pluginReportedHeight(reported: { src: string; height: number }, src: string): number {
  return reported.src === src ? reported.height : 0;
}

// The host no longer measures plugin content. A height reported through
// `$u.setHeight` wins over the manifest's fixed height, and a plugin that
// declares neither falls back to the default.
export function pluginCardHeight(declaredHeight: number, reportedHeight: number): number {
  const reported = Number.isFinite(reportedHeight) && reportedHeight > 0 ? reportedHeight : 0;
  if (reported > 0) return reported;
  const declared = Number.isFinite(declaredHeight) && declaredHeight > 0 ? declaredHeight : 0;
  if (declared > 0) return declared;
  return PLUGIN_DEFAULT_HEIGHT;
}

// Clamps a plugin-declared or plugin-reported height. Invalid values (0,
// negative, non-finite) stay 0 so a caller that bypasses pluginCardHeight does
// not accidentally pin the card to the cap.
export function clampPluginHeight(height: number, max = pluginMaxHeight()): number {
  if (!Number.isFinite(height) || height <= 0) return 0;
  const rounded = Math.round(height);
  // Without a measurable viewport (hidden window, SSR) there is no cap to apply.
  if (!Number.isFinite(max) || max <= 0) return rounded;
  return Math.min(rounded, max);
}
