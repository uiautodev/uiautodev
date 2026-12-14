// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

// The Wails desktop webview ignores target=_blank, so the raw OpenAPI link did
// nothing when clicked there. It must open through the compat helper, like the
// other external links: the browser build opens a new tab, the desktop a real
// browser window.
test("the raw OpenAPI link opens outside the desktop webview", async () => {
  const source = await Bun.file(new URL("./+page.svelte", import.meta.url)).text();

  expect(source).toContain('import { openExternalURL } from "$lib/compat";');
  expect(source).toContain("const rawSpecURL = `${baseURL}/openapi.json`;");
  expect(source).toContain("onclick={() => openExternalURL(rawSpecURL)}");
  expect(source).toContain('{$t("api.rawSpec")}');
  // A plain anchor with a blank target is a no-op on Wails.
  expect(source).not.toContain('target="_blank"');
});
