// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

// The header used to have no way back to the repository. The link details live
// in the shared GithubButton so the device page can use the same button.
test("AppHeader uses the shared GitHub repository button", async () => {
  const source = await Bun.file(new URL("./AppHeader.svelte", import.meta.url)).text();

  expect(source).toContain('import GithubButton from "$lib/components/ui/github-button/github-button.svelte";');
  expect(source).toContain("<GithubButton />");
  // URL, label and openExternalURL are owned by the shared component.
  expect(source).not.toContain("https://github.com/uiautodev/uiautodev");
  expect(source).not.toContain("openExternalURL");
  // No hardcoded label text: the tooltip and the aria-label share the i18n key.
  expect(source).not.toContain("GitHub Repository");
  expect(source).not.toContain("GitHub 仓库");
});

test("the GitHub icon follows the current text colour", async () => {
  const source = await Bun.file(
    new URL("./ui/github-button/github-button.svelte", import.meta.url),
  ).text();

  expect(source).toContain("fill-current");
  expect(source).toContain("text-foreground");
});

test("common.github labels are translated in every locale", async () => {
  for (const locale of ["zh-CN", "en"]) {
    const messages = await Bun.file(new URL(`../i18n/locales/${locale}.json`, import.meta.url)).json();
    expect(messages.common.github.length).toBeGreaterThan(0);
    expect(messages.common.githubStars.length).toBeGreaterThan(0);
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
  expect(source).toContain("flex flex-wrap items-center");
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
