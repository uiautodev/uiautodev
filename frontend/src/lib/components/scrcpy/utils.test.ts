// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import { fitContained } from "./utils";

// The canvas wrapper is sized to the drawn frame so the ring cursor, the
// overlays and the side toolbar stay attached to the video. The frame must
// keep the screen ratio, fill the box on the limiting axis and never overflow
// it, which is what `object-fit: contain` does for the bitmap.
test("a portrait screen fills the width when the box is wider than the ratio", () => {
  const frame = fitContained(1080, 1920, 400, 800);
  expect(frame.width).toBeCloseTo(400);
  expect(frame.height).toBeCloseTo((400 * 1920) / 1080);
  expect(frame.height).toBeLessThanOrEqual(800);
});

test("a portrait screen fills the height when the box is narrower than the ratio", () => {
  const frame = fitContained(1080, 1920, 400, 500);
  expect(frame.width).toBeCloseTo((500 * 1080) / 1920);
  expect(frame.height).toBeCloseTo(500);
  expect(frame.width).toBeLessThanOrEqual(400);
});

test("a landscape screen fills the height of a short box", () => {
  const frame = fitContained(1920, 1080, 1000, 400);
  expect(frame.width).toBeCloseTo((400 * 1920) / 1080);
  expect(frame.height).toBeCloseTo(400);
  expect(frame.width).toBeLessThanOrEqual(1000);
});

test("an unmeasured stage or an unknown screen size fits nothing", () => {
  expect(fitContained(1080, 1920, 0, 0)).toEqual({ width: 0, height: 0 });
  expect(fitContained(1080, 1920, 400, 0)).toEqual({ width: 0, height: 0 });
  expect(fitContained(0, 0, 400, 800)).toEqual({ width: 0, height: 0 });
});
