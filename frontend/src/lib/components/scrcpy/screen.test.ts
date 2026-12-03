// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

// The wrapper must be exactly the drawn frame, in every engine and on both
// orientations: a wrapper that fills the stage instead leaves a wide empty strip
// between a portrait screen and the right-hand toolbar, and offsets the ring
// cursor and the overlays from the video. CSS aspect-ratio alone cannot shrink
// both axes once the width is the limiting one, so the frame is fitted in
// script (see fitContained) and applied as inline pixel sizes.
test("canvas wrapper is sized to the fitted video frame", async () => {
  const source = await Bun.file(new URL("./screen.svelte", import.meta.url)).text();
  const wrapperTag = source.match(/<div\s+class="relative flex max-h-full[^"]*"[\s\S]*?>/)?.[0] ?? "";
  expect(wrapperTag).toContain("style:width={fitSize.width");
  expect(wrapperTag).toContain("style:height={fitSize.height");
  expect(wrapperTag).toContain("style:aspect-ratio");
  expect(wrapperTag).toContain("isPortrait");
  expect(wrapperTag).toContain("screenWidth");
  expect(wrapperTag).toContain("screenHeight");
  // The video stays start-aligned inside the wrapper: the wrapper already equals
  // the video, and centering a smaller video would move it away from the ring
  // cursor and the overlays, which share the wrapper's origin.
  expect(wrapperTag).toContain("items-start");
  expect(wrapperTag).toContain("justify-start");
});

// The stage is measured and centers the video on both axes; because the video is
// fitted to the stage it touches two stage edges whenever one axis is limiting.
test("the stage centers the video and is measured", async () => {
  const source = await Bun.file(new URL("./screen.svelte", import.meta.url)).text();
  const stageTag =
    source.match(/<div\s+class="relative flex min-h-0 w-full flex-1[^"]*"[\s\S]*?>/)?.[0] ?? "";
  expect(stageTag).toContain("items-center");
  expect(stageTag).toContain("justify-center");
  expect(stageTag).toContain("{@attach stageSize.observe}");
  expect(source).toContain("const stageSize = useElementSize()");
});

// WebKit only constrains the canvas when the whole height chain is definite.
// Keep the column between the screen header and the canvas full height and the
// stage flexible, otherwise the desktop app leaves a large empty band above and
// below a portrait screen while Chromium looks fine.
test("screen body keeps a definite height chain", async () => {
  const source = await Bun.file(new URL("./screen.svelte", import.meta.url)).text();
  const mainTag = source.match(/<main class="[^"]*"[\s\S]*?>/)?.[0] ?? "";
  expect(mainTag).toContain("flex-1");
  expect(mainTag).toContain("min-h-0");
  expect(mainTag).toContain("flex-col");

  const bodyTag = source.match(/<div class="flex h-full min-h-0 w-full flex-col"[\s\S]*?>/)?.[0] ?? "";
  expect(bodyTag).not.toBe("");

  const stageTag =
    source.match(/<div\s+class="relative flex min-h-0 w-full flex-1[^"]*"[\s\S]*?>/)?.[0] ?? "";
  expect(stageTag).toContain("flex-1");
  expect(stageTag).toContain("min-h-0");
});

// A landscape stream gets a horizontal toolbar stacked above the canvas instead
// of a vertical one stealing width. The toolbar shares the canvas' width, so it
// stays attached to both canvas edges, and its height is measured because it is
// not available to the video.
test("landscape stacks a horizontal toolbar above the canvas", async () => {
  const source = await Bun.file(new URL("./screen.svelte", import.meta.url)).text();
  expect(source).toContain("{#if isPortrait}");
  expect(source).toContain('{@render toolToolbar("vertical")}');
  expect(source).toContain('{@render toolToolbar("horizontal")}');
  expect(source).toMatch(/class="flex min-h-0 flex-col items-stretch"[\s\S]*?style:width={fitSize\.width/);
  expect(source).toMatch(/\{@attach toolBarSize\.observe\}[\s\S]*?\{@render toolToolbar\("horizontal"\)\}/);
  expect(source).toContain("const toolBarSize = useElementSize()");
});
