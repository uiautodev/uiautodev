export const OFFICIAL_PLUGIN_PREFIX = "uiautodev-";

export function isOfficialPlugin(id: string): boolean {
  return id.startsWith(OFFICIAL_PLUGIN_PREFIX);
}

// A card plugin may grow with its content, but never beyond half of the
// monitor height; taller content scrolls inside the iframe.
export const PLUGIN_MAX_HEIGHT_RATIO = 0.5;

export function pluginMaxHeight(screenHeight = window.screen.height): number {
  return Math.round(screenHeight * PLUGIN_MAX_HEIGHT_RATIO);
}

// Clamps a plugin-declared or plugin-reported height. A non-positive or
// non-finite height means "not set", which falls back to the max so a plugin
// that never reports its size is still visible instead of collapsing to 0.
export function clampPluginHeight(height: number, max = pluginMaxHeight()): number {
  if (!Number.isFinite(height) || height <= 0) return max;
  return Math.min(Math.round(height), max);
}
