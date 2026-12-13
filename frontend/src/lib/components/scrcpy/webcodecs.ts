import { WebCodecsVideoDecoder } from "@yume-chan/scrcpy-decoder-webcodecs";

/**
 * Whether the WebCodecs path can actually be used in this webview.
 *
 * The library only checks that `VideoDecoder` exists, which is true even when
 * constructing one fails (for example when the webview's origin is not a secure
 * context). Such a failure happens inside `connect()`, so the client would keep
 * retrying the same doomed path forever. Probing the constructor once lets the
 * caller pick the software decoder instead.
 */
export function isWebCodecsUsable(): boolean {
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
