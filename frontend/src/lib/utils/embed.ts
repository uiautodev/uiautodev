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
 * Parse the iframe query string. An unknown mode falls back to read-only so a
 * typo in an embedded URL can never grant control.
 */
export function parseEmbedParams(params: URLSearchParams): EmbedParams {
  const modeValue = params.get("mode");
  const mode = isEmbedMode(modeValue) ? modeValue : DEFAULT_EMBED_MODE;
  return { mode, accessMode: accessModeFor(mode) };
}
