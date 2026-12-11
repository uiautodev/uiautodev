import type { ScreenHandler } from "$lib/components/scrcpy/types";
import {
  registerScreenControlEntry,
  type ScreenControlEntry,
  type ScreenControlHandle,
  type ScreenControlRegistration,
} from "./screen-control";

export type { ScreenControlEntry, ScreenControlHandle, ScreenControlRegistration };

export const screenControls = $state<Record<string, ScreenControlEntry | undefined>>({});

// Recording outlives the button: the tab unmounts its content when the user
// switches tabs, so the flags are kept per device instead of in the component.
export const screenRecording = $state<Record<string, boolean>>({});

export function registerScreenControl(deviceId: string, registration: ScreenControlRegistration): ScreenControlHandle {
  return registerScreenControlEntry(screenControls, screenRecording, deviceId, registration);
}

/** Clear the remembered recording flag, e.g. when the recorder was dropped. */
export function resetScreenRecording(deviceId: string): void {
  delete screenRecording[deviceId];
}

/**
 * Start or stop recording on the handler behind a screen. The flag is kept in
 * one place so the header button and the right-click menu never disagree, and
 * connection failures are logged instead of becoming unhandled rejections.
 */
export async function toggleScreenRecording(deviceId: string, handler: ScreenHandler): Promise<void> {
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
