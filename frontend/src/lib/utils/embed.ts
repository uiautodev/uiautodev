import type { DeviceAccessMode } from "$lib/api/schemas";

// The read-only mode is called `readonly` in both the embed URL and the
// presence API, so the permission is obvious to whoever builds the iframe.
export const EMBED_MODE_LIST = ["readonly", "control"] as const;
export type EmbedMode = (typeof EMBED_MODE_LIST)[number];

export const DEFAULT_EMBED_MODE: EmbedMode = "readonly";

export interface EmbedParams {
  mode: EmbedMode;
  /** Presence access level requested for the embedded device. */
  accessMode: DeviceAccessMode;
}

export function isEmbedMode(value: string | null): value is EmbedMode {
  return value !== null && (EMBED_MODE_LIST as readonly string[]).includes(value);
}

export function accessModeFor(mode: EmbedMode): DeviceAccessMode {
  return mode === "control" ? "control" : "readonly";
}

/**
 * Whether a pathname is a single-device embed route (`/device/<id>/embed`),
 * ignoring the SvelteKit base path. The root layout hides the site footer for
 * these routes, so the iframe only contains the device screen.
 */
export function isEmbedPath(pathname: string, base = ""): boolean {
  const path = base && pathname.startsWith(base) ? pathname.slice(base.length) : pathname;
  return /^\/device\/[^/]+\/embed\/?$/.test(path);
}

/**
 * Parse the iframe query string. An unknown mode falls back to read-only so a
 * typo in an embedded URL can never grant control.
 */
export function parseEmbedParams(params: URLSearchParams): EmbedParams {
  const modeValue = params.get("mode");
  const mode = isEmbedMode(modeValue) ? modeValue : DEFAULT_EMBED_MODE;
  return { mode, accessMode: accessModeFor(mode) };
}

/** Path of the single-device embed route, with the explicit mode query. */
export function embedPath(deviceId: string, mode: EmbedMode = DEFAULT_EMBED_MODE): string {
  return `/device/${encodeURIComponent(deviceId)}/embed?mode=${mode}`;
}

/** Absolute embed URL for an iframe `src`, keeping a SvelteKit base path. */
export function embedUrl(origin: string, base: string, deviceId: string, mode: EmbedMode): string {
  return `${origin}${base}${embedPath(deviceId, mode)}`;
}

/** Ready-to-paste iframe snippet for third-party pages. */
export function embedIframeCode(url: string): string {
  return `<iframe src="${url}" style="width: 360px; height: 640px; border: 0" allowfullscreen></iframe>`;
}
