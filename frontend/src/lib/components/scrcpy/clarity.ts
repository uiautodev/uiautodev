export const VIDEO_CLARITY_IDS = ["hd", "standard", "smooth"] as const;

export type VideoClarityId = (typeof VIDEO_CLARITY_IDS)[number];

export const DEFAULT_VIDEO_CLARITY: VideoClarityId = "hd";

export interface VideoClarityOption {
  id: VideoClarityId;
  /** Short badge shown in the toolbar and dialog. */
  badge: string;
  /** Maximum long edge in scrcpy's max_size parameter. Omitted for original quality. */
  maxSize?: number;
  /** Frames per second requested from scrcpy. Omitted for original quality. */
  maxFps?: number;
  /** Optional video bit rate in bits per second. Omitted for original quality. */
  videoBitRate?: number;
}

export const VIDEO_CLARITIES: readonly VideoClarityOption[] = [
  // Original quality: omit max_size, max_fps and video_bit_rate limits.
  { id: "hd", badge: "HQ" },
  { id: "standard", badge: "SD", maxSize: 1080, maxFps: 30, videoBitRate: 4_000_000 },
  { id: "smooth", badge: "LQ", maxSize: 720, maxFps: 15, videoBitRate: 2_000_000 },
];

export function findVideoClarity(id: VideoClarityId | null | undefined): VideoClarityOption | undefined {
  if (!id) return undefined;
  return VIDEO_CLARITIES.find((option) => option.id === id);
}

export function clarityBadge(id: VideoClarityId | null | undefined): string {
  return findVideoClarity(id)?.badge ?? findVideoClarity(DEFAULT_VIDEO_CLARITY)?.badge ?? "HQ";
}

export interface AndroidStreamLimits {
  maxSize: number;
  maxFps: number;
  videoBitRate?: number;
}

// Caller-supplied limits are upper bounds: a clarity preset may only tighten
// them, never silently drop them (e.g. multi-device previews pass a smaller
// maxSize/maxFps than the device page defaults).
export function androidStreamLimits(
  clarity: VideoClarityOption | undefined,
  maxSize: number,
  maxFps: number,
): AndroidStreamLimits {
  return {
    maxSize: clarity?.maxSize ? Math.min(maxSize, clarity.maxSize) : maxSize,
    maxFps: clarity?.maxFps ? Math.min(maxFps, clarity.maxFps) : maxFps,
    videoBitRate: clarity?.videoBitRate,
  };
}

export interface ClarityDetail {
  key: string;
  bitrate: number;
}

// iOS streams only accept a bitrate limit, so the dialog must not advertise
// resolution or frame-rate caps there.
export function clarityDetail(option: VideoClarityOption, platform: string): ClarityDetail {
  const bitrate = (option.videoBitRate ?? 0) / 1_000_000;
  if (platform === "ios") {
    return {
      key: option.id === "hd" ? "screen.clarityDialog.iosHdDetail" : "screen.clarityDialog.bitrateDetail",
      bitrate,
    };
  }
  return {
    key: option.id === "hd" ? "screen.clarityDialog.hdDetail" : `screen.clarityDialog.${option.id}Detail`,
    bitrate,
  };
}
