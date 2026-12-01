import type { DeviceAccessMode } from "$lib/api/schemas";

export const EMBED_PLATFORM_LIST = ["android", "ios", "harmony", "demo"] as const;
export type EmbedPlatform = (typeof EMBED_PLATFORM_LIST)[number];

// The read-only mode is called `readonly` in both the embed URL and the
// presence API, so the permission is obvious to whoever builds the iframe.
export const EMBED_MODE_LIST = ["readonly", "control"] as const;
export type EmbedMode = (typeof EMBED_MODE_LIST)[number];

export const DEFAULT_EMBED_PLATFORM: EmbedPlatform = "android";
export const DEFAULT_EMBED_MODE: EmbedMode = "readonly";

export interface EmbedParams {
  platform: EmbedPlatform;
  mode: EmbedMode;
  /** Presence access level requested for the devices shown by the page. */
  accessMode: DeviceAccessMode;
}

export function isEmbedPlatform(value: string | null): value is EmbedPlatform {
  return value !== null && (EMBED_PLATFORM_LIST as readonly string[]).includes(value);
}

export function isEmbedMode(value: string | null): value is EmbedMode {
  return value !== null && (EMBED_MODE_LIST as readonly string[]).includes(value);
}

export function accessModeFor(mode: EmbedMode): DeviceAccessMode {
  return mode === "control" ? "control" : "readonly";
}

/**
 * Parse the iframe query string. Unknown values fall back to the safe defaults
 * (Android, read-only) so a typo in an embedded URL can never grant control.
 */
export function parseEmbedParams(params: URLSearchParams): EmbedParams {
  const platformValue = params.get("platform");
  const modeValue = params.get("mode");
  const mode = isEmbedMode(modeValue) ? modeValue : DEFAULT_EMBED_MODE;
  return {
    platform: isEmbedPlatform(platformValue) ? platformValue : DEFAULT_EMBED_PLATFORM,
    mode,
    accessMode: accessModeFor(mode),
  };
}
