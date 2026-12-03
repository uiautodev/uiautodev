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
