// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

const pageSource = new URL("../../../routes/device/[id]/+page.svelte", import.meta.url);

// The device page has its own header instead of the shared AppHeader. It must
// expose the repository entry as well, and open it through the compat helper so
// the Wails webview keeps the current device state.
test("device page links to the GitHub repository", async () => {
  const source = await Bun.file(pageSource).text();

  expect(source).toContain('const repositoryURL = "https://github.com/uiautodev/uiautodev";');
  expect(source).toContain("onclick={() => openExternalURL(repositoryURL)}");
  expect(source).toContain('import { openExternalURL } from "$lib/compat";');
  expect(source).toContain('import GithubIcon from "$lib/components/icons/github.svelte";');
  expect(source).toContain('const githubLabel = $derived($t("common.github"));');
  expect(source).toContain("aria-label={githubLabel}");
  // No hardcoded label text: the tooltip and the aria-label share the i18n key.
  expect(source).not.toContain("GitHub Repository");
  expect(source).not.toContain("GitHub 仓库");
});

test("the GitHub entry sits at the far right of the device header", async () => {
  const source = await Bun.file(pageSource).text();

  // The screenshot in the issue points at the trailing controls (language,
  // layout, theme); the GitHub icon must follow them.
  const themeToggle = source.indexOf("<ThemeToggle />");
  const themeWrapperEnd = source.indexOf("</div>", themeToggle);
  const githubEntry = source.indexOf("<GithubIcon />");
  expect(githubEntry).toBeGreaterThan(themeWrapperEnd);

  // It stays visible on narrow screens, unlike the controls hidden below sm.
  const githubMarkup = source.slice(source.lastIndexOf("<Tooltip.Root>", githubEntry), githubEntry);
  expect(githubMarkup).not.toContain("hidden");
});
