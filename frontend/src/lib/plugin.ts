export const OFFICIAL_PLUGIN_PREFIX = "uiautodev-";

export function isOfficialPlugin(id: string): boolean {
  return id.startsWith(OFFICIAL_PLUGIN_PREFIX);
}

// A card plugin may grow with its content, but never beyond half of the space
// it actually lives in; taller content scrolls inside the iframe.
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

// A manifest height is a floor rather than a fixed size: plugins use it to
// reserve space before their content renders, so a later report of a smaller
// content height must not collapse the card (the plugin would flicker). Content
// taller than the declaration still grows the card, up to the cap.
export function pluginCardHeight(declaredHeight: number, reportedHeight: number): number {
  const declared = Number.isFinite(declaredHeight) && declaredHeight > 0 ? declaredHeight : 0;
  const reported = Number.isFinite(reportedHeight) && reportedHeight > 0 ? reportedHeight : 0;
  return Math.max(declared, reported);
}

// Clamps a plugin-declared or plugin-reported height. An unset height (0,
// negative, non-finite) stays 0 on purpose: the iframe is then 0px tall so the
// injected plugin_runtime.js measures the content itself, while stretching it to
// the cap would make the runtime report the iframe viewport back as the content
// height.
export function clampPluginHeight(height: number, max = pluginMaxHeight()): number {
  if (!Number.isFinite(height) || height <= 0) return 0;
  const rounded = Math.round(height);
  // Without a measurable viewport (hidden window, SSR) there is no cap to apply.
  if (!Number.isFinite(max) || max <= 0) return rounded;
  return Math.min(rounded, max);
}
