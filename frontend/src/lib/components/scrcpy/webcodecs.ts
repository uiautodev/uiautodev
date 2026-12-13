import { WebCodecsVideoDecoder } from "@yume-chan/scrcpy-decoder-webcodecs";

let usable: boolean | undefined;

/**
 * Whether the WebCodecs path can actually be used in this webview.
 *
 * The library only checks that `VideoDecoder` exists, which is true even when
 * constructing one fails (for example when the webview exposes the interface
 * but no decoder implementation is available). Such a failure happens inside
 * `connect()`, so the client would keep retrying the same doomed path forever.
 * Probing the constructor lets the caller pick the software decoder instead.
 *
 * The result is cached because the same answer drives two connected decisions:
 * the requested encoder parameters (the software decoder needs a Baseline H.264
 * stream) and the decoder chosen in `connect()`. Re-probing between them could
 * request a Baseline stream for WebCodecs, or request a regular stream and then
 * hand it to TinyH264, which only supports Baseline.
 */
export function isWebCodecsUsable(): boolean {
  if (usable === undefined) {
    usable = probeWebCodecs();
  }
  return usable;
}

function probeWebCodecs(): boolean {
  if (!WebCodecsVideoDecoder.isSupported) {
    return false;
  }
  try {
    const decoder = new VideoDecoder({ output: () => {}, error: () => {} });
    decoder.close();
    return true;
  } catch (e) {
    console.warn("[scrcpy] WebCodecs is exposed but unusable:", e);
    return false;
  }
}

/** Test seam: forget the cached probe result. */
export function resetWebCodecsUsableCache(): void {
  usable = undefined;
}
