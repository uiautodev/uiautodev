import type { AndroidKeyCode } from "@yume-chan/scrcpy";
import type { ScreenHandler } from "$lib/components/scrcpy/types";

// Data the device page's "common" tab needs to drive the screen that lives in
// the other pane. Each mounted screen registers itself here so the toolbar does
// not have to know which platform component rendered it.
export interface ScreenControlEntry {
  handler: ScreenHandler;
  /** Snapshot with the screen.svelte canvas fallback, not just handler.snapshot. */
  snapshot: () => Promise<Blob>;
  openCrop: () => void;
  openEncoder: () => void;
  screenWidth: number;
  screenHeight: number;
  supportedKeys: AndroidKeyCode[];
  control: boolean;
  cropActive: boolean;
  encoderPicker: boolean;
  encoderActive: boolean;
  /**
   * Identity of the registration that owns this entry. The stores are Svelte
   * `$state` proxies, so reading an entry back yields a proxy and `=== entry`
   * never matches the raw object; a primitive token survives the proxy.
   */
  readonly token: number;
}

export interface ScreenControlRegistration {
  handler: ScreenHandler;
  snapshot: () => Promise<Blob>;
  openCrop: () => void;
  openEncoder: () => void;
}

export interface ScreenControlUpdatePatch extends Partial<
  Pick<
    ScreenControlEntry,
    "screenWidth" | "screenHeight" | "supportedKeys" | "control" | "cropActive" | "encoderPicker" | "encoderActive"
  >
> {}

export interface ScreenControlHandle {
  /** Patch the entry, but only while this registration still owns it. */
  update(patch: ScreenControlUpdatePatch): void;
  /** Remove the entry (and the recording flag) if this registration still owns it. */
  unregister(): void;
}

let nextToken = 0;

// Works on plain records so the registration rules can be unit-tested without
// a component runtime; the $state wrapper in screen-control.svelte.ts passes
// its proxied stores straight through.
export function registerScreenControlEntry(
  screenControls: Record<string, ScreenControlEntry | undefined>,
  screenRecording: Record<string, boolean>,
  deviceId: string,
  registration: ScreenControlRegistration,
): ScreenControlHandle {
  const token = ++nextToken;
  const entry: ScreenControlEntry = {
    ...registration,
    token,
    screenWidth: 0,
    screenHeight: 0,
    supportedKeys: [],
    control: false,
    cropActive: false,
    encoderPicker: false,
    encoderActive: false,
  };
  screenControls[deviceId] = entry;
  return {
    update(patch) {
      const current = screenControls[deviceId];
      // A newer mount for the same device may have replaced this entry (the
      // group-control grid renders several screens per device); a stale screen
      // must not overwrite the fields of the one the toolbar points at.
      if (!current || current.token !== token) return;
      Object.assign(current, patch);
    },
    unregister() {
      const current = screenControls[deviceId];
      if (!current || current.token !== token) return;
      delete screenControls[deviceId];
      // The recorder dies with the screen: its connection is disposed on
      // unmount, so a remembered "recording" flag would only lie.
      delete screenRecording[deviceId];
    },
  };
}
