import type { CopyStatus } from "$lib/utils/clipboard";

/**
 * Captures a screenshot and writes it to the host clipboard. Returns a status
 * instead of throwing so the toolbar button and the context menu can share the
 * same success/failure feedback.
 */
export async function copyScreenshotToClipboard(snapshot: () => Promise<Blob>): Promise<CopyStatus> {
  try {
    const blob = await snapshot();
    if (typeof ClipboardItem === "undefined" || !navigator.clipboard?.write) {
      throw new Error("clipboard images are not supported by this browser");
    }
    await navigator.clipboard.write([new ClipboardItem({ "image/png": blob })]);
    return "success";
  } catch (err) {
    console.error("Failed to copy screenshot:", err);
    return "failure";
  }
}
