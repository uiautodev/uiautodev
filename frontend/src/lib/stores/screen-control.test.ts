// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import { toggleScreenRecordingEntry } from "./screen-control";

function makeHandler(overrides = {}) {
  return {
    mount: () => () => {},
    injectTouch: () => {},
    injectKeyCode: () => {},
    startRecord: () => {},
    stopRecord: () => {},
    ...overrides,
  };
}

test("the toggle starts and then stops the recorder on the same handler", async () => {
  const recording = {};
  let started = 0;
  let stopped = 0;
  const handler = makeHandler({
    startRecord: () => started++,
    stopRecord: () => stopped++,
  });

  await toggleScreenRecordingEntry(recording, "d1", handler);
  expect(started).toBe(1);
  expect(recording.d1).toBe(true);

  await toggleScreenRecordingEntry(recording, "d1", handler);
  expect(stopped).toBe(1);
  expect(recording.d1).toBe(false);
});

test("a failed stop still clears the flag", async () => {
  const recording = { d1: true };
  const handler = makeHandler({
    stopRecord: () => {
      throw new Error("device offline");
    },
  });

  await toggleScreenRecordingEntry(recording, "d1", handler);
  // Otherwise the toolbar would stay on "stop recording" forever.
  expect(recording.d1).toBe(false);
});

test("a synchronous start failure keeps the screen out of the recording state", async () => {
  const recording = {};
  const handler = makeHandler({
    startRecord: () => {
      throw new Error("device offline");
    },
  });

  await toggleScreenRecordingEntry(recording, "d1", handler);
  expect(recording.d1).toBeUndefined();
});

test("the record button delegates to the shared toggle helper", async () => {
  const button = await Bun.file(new URL("../components/scrcpy/button-record.svelte", import.meta.url)).text();
  expect(button).toContain("toggleScreenRecording");

  const store = await Bun.file(new URL("./screen-control.svelte.ts", import.meta.url)).text();
  expect(store).toContain("toggleScreenRecordingEntry");
  expect(store).toContain("screenRecording");
});
