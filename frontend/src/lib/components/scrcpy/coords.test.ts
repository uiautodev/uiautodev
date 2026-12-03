// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import { relativePoint, videoPoint } from "./coords";

const video = { width: 1080, height: 2400 };

// A portrait video inside a wider pane is height constrained and centered
// horizontally: the canvas rect starts at a non-zero left offset.
test("horizontally centered canvas maps the center tap to the video center", () => {
  const rect = { left: 300, top: 40, width: 540, height: 1200 };
  const point = videoPoint(rect.left + rect.width / 2, rect.top + rect.height / 2, rect, video.width, video.height);
  expect(point).toEqual({ x: 540, y: 1200 });
});

// A portrait video inside a narrow pane is width constrained and centered
// vertically: the rect starts at a non-zero top offset.
test("vertically centered canvas maps the center tap to the video center", () => {
  const rect = { left: 20, top: 180, width: 360, height: 800 };
  const point = videoPoint(rect.left + rect.width / 2, rect.top + rect.height / 2, rect, video.width, video.height);
  expect(point).toEqual({ x: 540, y: 1200 });
});

test("scaled canvas maps fractions onto the full video resolution", () => {
  const rect = { left: 100, top: 50, width: 270, height: 600 };
  expect(videoPoint(rect.left + rect.width * 0.25, rect.top + rect.height * 0.75, rect, 1080, 2400)).toEqual({
    x: 270,
    y: 1800,
  });
});

test("canvas corners map to the video corners", () => {
  const rect = { left: 137, top: 89, width: 480, height: 960 };
  expect(videoPoint(rect.left, rect.top, rect, 1080, 2400)).toEqual({ x: 0, y: 0 });
  expect(videoPoint(rect.left + rect.width, rect.top + rect.height, rect, 1080, 2400)).toEqual({
    x: 1080,
    y: 2400,
  });
});

test("points outside the canvas are clamped to its edges", () => {
  const rect = { left: 100, top: 100, width: 400, height: 800 };
  expect(relativePoint(0, 0, rect)).toEqual({ x: 0, y: 0 });
  expect(relativePoint(1000, 2000, rect)).toEqual({ x: 1, y: 1 });
});

test("an empty rect does not produce NaN coordinates", () => {
  expect(relativePoint(10, 10, { left: 0, top: 0, width: 0, height: 0 })).toEqual({ x: 0, y: 0 });
});
