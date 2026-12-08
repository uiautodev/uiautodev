// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

// With many plugin tabs the strip used to grow past the pane and the rightmost
// tabs could not be reached. It now scrolls horizontally and a mouse wheel pans
// it, while still fitting the tabs when the pane is wide enough.
test("the device tab strip scrolls when its tabs do not fit", async () => {
  const source = await Bun.file(new URL("./CardsContainer.svelte", import.meta.url)).text();

  expect(source).toContain('import { scrollTabsOnWheel } from "$lib/utils/scroll-tabs";');
  expect(source).toContain("w-fit max-w-full");
  expect(source).toContain("overflow-x-auto");
  expect(source).toContain("overflow-y-hidden");
  expect(source).toContain("onwheel={scrollTabsOnWheel}");
});
