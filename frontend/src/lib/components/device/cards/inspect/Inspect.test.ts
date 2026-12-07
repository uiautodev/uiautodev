// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

// The inspect tab used to be locked to a side-by-side split, which squeezed
// both halves in a narrow window. It now offers a stacked split, remembers the
// choice, and starts the new direction from an even split.
test("inspect tab can switch between side-by-side and stacked layouts", async () => {
  const source = await Bun.file(new URL("./Inspect.svelte", import.meta.url)).text();

  expect(source).toContain('useLocalStorage<InspectLayout>("device-inspect-layout", "horizontal")');
  expect(source).toContain('const INSPECT_LAYOUTS = ["horizontal", "vertical"] as const;');
  expect(source).toContain("direction={inspectLayout.current}");
  expect(source).toContain("{#key inspectLayout.current}");
  expect(source).toContain('$t("device.layout.toVertical")');
  expect(source).toContain('$t("device.layout.toHorizontal")');
  expect(source).toContain("{#if isStacked}");
  expect(source).toContain("<Columns2 size={16} />");
  expect(source).toContain("<Rows2 size={16} />");
});
