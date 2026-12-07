// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

test("inspect tab wires the toggle button to the persisted layout", async () => {
  const source = await Bun.file(new URL("./Inspect.svelte", import.meta.url)).text();

  expect(source).toContain("onclick={toggleInspectLayout}");
  expect(source).toContain('"device-inspect-layout"');
  expect(source).toContain("direction={inspectLayout}");
  expect(source).toContain("bind:this={paneGroup}");
});

// The header already has a device.layout.* toggle; the inspect toggle needs its
// own labels so the two buttons are distinguishable, and both locales must have
// them.
test("inspect layout toggle has its own labels in both locales", async () => {
  const keys = ["layoutToggle", "layoutToVertical", "layoutToHorizontal"];

  for (const locale of ["zh-CN", "en"]) {
    const path = new URL(`../../../../i18n/locales/${locale}.json`, import.meta.url);
    const messages = await Bun.file(path).json();
    for (const key of keys) {
      expect(messages.device.inspect[key]).toBeString();
      expect(messages.device.inspect[key]).not.toBe("");
    }
  }
});
