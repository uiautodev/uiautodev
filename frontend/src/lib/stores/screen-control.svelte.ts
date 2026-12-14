import type { ScreenHandler } from "$lib/components/scrcpy/types";
import { toggleScreenRecordingEntry } from "./screen-control";

// Recording outlives the button: the screen can unmount while the recorder is
// still running, so the flags are kept per device instead of in the component.
export const screenRecording = $state<Record<string, boolean>>({});

/** Clear the remembered recording flag, e.g. when the recorder was dropped. */
export function resetScreenRecording(deviceId: string): void {
  delete screenRecording[deviceId];
}

/** Start or stop recording on the screen's handler and keep the shared flag in sync. */
export async function toggleScreenRecording(deviceId: string, handler: ScreenHandler): Promise<void> {
  return toggleScreenRecordingEntry(screenRecording, deviceId, handler);
}
