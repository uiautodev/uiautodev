// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

// The header used to have no way back to the repository. A plain anchor would
// navigate the Wails webview away from the app (losing device state), so the
// entry point must open the URL through the compat helper.
test("AppHeader links to the GitHub repository", async () => {
  const source = await Bun.file(new URL("./AppHeader.svelte", import.meta.url)).text();

  expect(source).toContain('const repositoryURL = "https://github.com/uiautodev/uiautodev";');
  expect(source).toContain("onclick={() => openExternalURL(repositoryURL)}");
  expect(source).toContain('import { openExternalURL } from "$lib/compat";');
  expect(source).toContain('const githubLabel = $derived($t("common.github"));');
  expect(source).toContain("aria-label={githubLabel}");
  // No hardcoded label text: the tooltip and the aria-label share the i18n key.
  expect(source).not.toContain("GitHub Repository");
  expect(source).not.toContain("GitHub 仓库");
});

test("the GitHub icon follows the current text colour", async () => {
  const source = await Bun.file(new URL("./icons/github.svelte", import.meta.url)).text();

  expect(source).toContain('fill="currentColor"');
  expect(source).toContain("{...restProps}");
});

test("common.github is translated in every locale", async () => {
  for (const locale of ["zh-CN", "en"]) {
    const messages = await Bun.file(new URL(`../i18n/locales/${locale}.json`, import.meta.url)).json();
    expect(messages.common.github.length).toBeGreaterThan(0);
  }
});

test("AppHeader has an API documentation entry", async () => {
  const source = await Bun.file(new URL("./AppHeader.svelte", import.meta.url)).text();

  expect(source).toContain('onclick={() => goto("/docs")}');
  expect(source).toContain('active === "api"');
  expect(source).toContain('{$t("api.nav")}');
  // No hardcoded navigation label: every locale owns the text.
  expect(source).not.toContain(">API<");
});

test("navigation collapses to icons on narrow screens", async () => {
  const source = await Bun.file(new URL("./AppHeader.svelte", import.meta.url)).text();

  // The 5 nav entries plus the right-side controls no longer fit a 390px
  // viewport, so labels are hidden below md and both groups may wrap.
  expect(source).toContain('flex flex-wrap items-center');
  expect(source).toContain('class="hidden md:inline"');
  expect(source).toContain('class="ml-auto flex flex-wrap items-center justify-end gap-2"');
});

test("api.* navigation strings are translated in every locale", async () => {
  for (const locale of ["zh-CN", "en"]) {
    const messages = await Bun.file(new URL(`../i18n/locales/${locale}.json`, import.meta.url)).json();
    for (const key of ["title", "nav", "request", "response", "notes", "searchPlaceholder"]) {
      expect(messages.api[key].length).toBeGreaterThan(0);
    }
  }
});
