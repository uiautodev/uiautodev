// Bun's test runner types are not part of the SvelteKit config.
// @ts-nocheck
import { expect, test } from "bun:test";

// The Wails desktop webview drops target=_blank requests, so the raw OpenAPI
// link did nothing when clicked there. Keep the anchor for the web build (copy
// link, middle-click) and route only the desktop click to the system browser.
test("the raw OpenAPI link opens outside the desktop webview", async () => {
  const source = await Bun.file(new URL("./+page.svelte", import.meta.url)).text();

  expect(source).toContain('import { isWailsEnv, openExternalURL } from "$lib/compat";');
  expect(source).toContain("const rawSpecURL = `${baseURL}/openapi.json`;");
  // The web build stays a real link.
  expect(source).toContain("href={rawSpecURL}");
  expect(source).toContain('target="_blank"');
  // The desktop click must be intercepted instead of opening a blank target.
  expect(source).toContain("if (isWailsEnv()) {");
  expect(source).toContain("event.preventDefault();");
  expect(source).toContain("void openExternalURL(rawSpecURL);");
  expect(source).toContain('{$t("api.rawSpec")}');
});
