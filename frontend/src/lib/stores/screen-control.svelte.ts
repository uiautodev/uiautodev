import type { AndroidKeyCode } from "@yume-chan/scrcpy";
import type { ScreenHandler } from "$lib/components/scrcpy/types";

// Data the device page's "common" tab needs to drive the screen that lives in
// the other pane. Each mounted screen registers itself here so the toolbar does
// not have to know which platform component rendered it.
export interface ScreenControlEntry {
  handler: ScreenHandler;
  screenWidth: number;
  screenHeight: number;
  supportedKeys: AndroidKeyCode[];
  control: boolean;
  cropActive: boolean;
  encoderPicker: boolean;
  encoderActive: boolean;
  openCrop: () => void;
  openEncoder: () => void;
}

export interface ScreenControlRegistration {
  handler: ScreenHandler;
  openCrop: () => void;
  openEncoder: () => void;
}

export const screenControls = $state<Record<string, ScreenControlEntry | undefined>>({});

// Recording outlives the button: the tab unmounts its content when the user
// switches tabs, so the flags are kept per device instead of in the component.
export const screenRecording = $state<Record<string, boolean>>({});

export function registerScreenControl(deviceId: string, registration: ScreenControlRegistration): () => void {
  const entry: ScreenControlEntry = {
    ...registration,
    screenWidth: 0,
    screenHeight: 0,
    supportedKeys: [],
    control: false,
    cropActive: false,
    encoderPicker: false,
    encoderActive: false,
  };
  screenControls[deviceId] = entry;
  return () => {
    if (screenControls[deviceId] === entry) {
      delete screenControls[deviceId];
    }
  };
}

export function updateScreenControl(
  deviceId: string,
  patch: Partial<
    Pick<
      ScreenControlEntry,
      "screenWidth" | "screenHeight" | "supportedKeys" | "control" | "cropActive" | "encoderPicker" | "encoderActive"
    >
  >,
): void {
  const entry = screenControls[deviceId];
  if (!entry) return;
  Object.assign(entry, patch);
}
