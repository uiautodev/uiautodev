// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import { registerScreenControlEntry } from "./screen-control";

function makeRegistration() {
  return {
    handler: {
      mount: () => () => {},
      injectTouch: () => {},
      injectKeyCode: () => {},
    },
    snapshot: () => Promise.resolve(new Blob()),
    openCrop: () => {},
    openEncoder: () => {},
  };
}

// Mimics Svelte's deep $state proxy closely enough for the registry rules:
// writing a raw object stores it, but reading it back returns a proxy of it,
// so comparing the stored value with the raw object never matches.
function proxyStore() {
  const proxyValue = (value) => {
    if (value === null || typeof value !== "object") return value;
    return new Proxy(value, {
      get(target, prop) {
        return proxyValue(target[prop]);
      },
    });
  };
  const target = {};
  return new Proxy(target, {
    get(t, prop) {
      return proxyValue(t[prop]);
    },
    set(t, prop, value) {
      t[prop] = value;
      return true;
    },
    deleteProperty(t, prop) {
      delete t[prop];
      return true;
    },
    has(t, prop) {
      return prop in t;
    },
  });
}

test("unregister clears the entry behind a $state-like proxy", () => {
  const controls = proxyStore();
  const recording = proxyStore();
  const handle = registerScreenControlEntry(controls, recording, "d1", makeRegistration());

  expect(controls.d1).toBeDefined();
  // The raw entry never equals what the proxied store hands back, which is why
  // the registry compares a primitive token instead of the entry object.
  const raw = { token: 1 };
  controls.d2 = raw;
  expect(controls.d2 === raw).toBe(false);

  handle.unregister();
  expect(controls.d1).toBeUndefined();
});

test("unregister also clears the remembered recording flag", () => {
  const controls = proxyStore();
  const recording = proxyStore();
  const handle = registerScreenControlEntry(controls, recording, "d1", makeRegistration());
  recording.d1 = true;

  handle.unregister();
  expect(recording.d1).toBeUndefined();
});

test("a stale screen cannot patch or unregister a newer registration", () => {
  const controls = proxyStore();
  const recording = proxyStore();
  const stale = registerScreenControlEntry(controls, recording, "d1", makeRegistration());
  const current = registerScreenControlEntry(controls, recording, "d1", makeRegistration());

  stale.update({ screenWidth: 111, control: true });
  expect(controls.d1.screenWidth).toBe(0);
  expect(controls.d1.control).toBe(false);

  current.update({ screenWidth: 222, control: true });
  expect(controls.d1.screenWidth).toBe(222);
  expect(controls.d1.control).toBe(true);

  recording.d1 = true;
  stale.unregister();
  // The newer registration still owns the entry and the recording flag.
  expect(controls.d1).toBeDefined();
  expect(recording.d1).toBe(true);

  current.unregister();
  expect(controls.d1).toBeUndefined();
  expect(recording.d1).toBeUndefined();
});

test("the toolbar copies through the screen's canvas-fallback snapshot", async () => {
  const source = await Bun.file(new URL("../components/device/cards/ScreenControls.svelte", import.meta.url)).text();
  expect(source).toContain("await screen?.snapshot()");
  expect(source).not.toContain("handler.snapshot?.()");
});

test("the screen registers its snapshot and can stay out of the registry", async () => {
  const source = await Bun.file(new URL("../components/scrcpy/screen.svelte", import.meta.url)).text();
  const registration = source.match(/registerScreenControl\(deviceId,\s*\{[\s\S]*?\}\)/)?.[0] ?? "";
  expect(registration).toContain("snapshot");
  expect(source).toContain("registerControl");
  expect(source).toContain("resetScreenRecording");
});

test("the record button delegates to the shared toggle helper", async () => {
  const button = await Bun.file(new URL("../components/scrcpy/button-record.svelte", import.meta.url)).text();
  expect(button).toContain("toggleScreenRecording");

  const store = await Bun.file(new URL("./screen-control.svelte.ts", import.meta.url)).text();
  const toggle = store.match(/export async function toggleScreenRecording[\s\S]*?\n\}/)?.[0] ?? "";
  expect(toggle).toContain("try");
  expect(toggle).toContain("finally");
  expect(toggle).toContain("screenRecording[deviceId] = false");
  // startRecord throws synchronously while the device is offline; it must not
  // become an unhandled rejection from the menu item or the header button.
  expect(toggle).toContain("catch");
});
