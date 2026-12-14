import type { ScreenHandler } from "$lib/components/scrcpy/types";

/**
 * Start or stop recording on the handler behind a screen, keeping the
 * per-device flag in one place so the toolbar button and the context menu never
 * disagree. Connection failures are logged instead of becoming unhandled
 * rejections.
 *
 * The flags are passed in so the rules can be unit-tested without a component
 * runtime; screen-control.svelte.ts passes its rune store through.
 */
export async function toggleScreenRecordingEntry(
  screenRecording: Record<string, boolean>,
  deviceId: string,
  handler: ScreenHandler,
): Promise<void> {
  if (screenRecording[deviceId]) {
    try {
      await handler.stopRecord?.();
    } catch (err) {
      console.error("Failed to stop screen recording:", err);
    } finally {
      // stopRecord throws when the device went offline mid-recording; the flag
      // must still clear or recording could never be started again.
      screenRecording[deviceId] = false;
    }
    return;
  }
  try {
    handler.startRecord?.();
    screenRecording[deviceId] = true;
  } catch (err) {
    // Android's startRecord throws synchronously while the device is offline.
    console.error("Failed to start screen recording:", err);
    delete screenRecording[deviceId];
  }
}
