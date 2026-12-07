// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

const componentSource = new URL("./github-button.svelte", import.meta.url);

// Both the app header and the device page render this component. A plain anchor
// would navigate the Wails webview away from the app (losing device state), so
// the URL must open through the compat helper.
test("the shared button links to the GitHub repository", async () => {
  const source = await Bun.file(componentSource).text();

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

// The icon used to only exist in the app header; the device page header must
// not copy the URL, label and tooltip markup again.
test("both headers compose the shared button", async () => {
  const pages = [
    new URL("../../AppHeader.svelte", import.meta.url),
    new URL("../../../../routes/device/[id]/+page.svelte", import.meta.url),
  ];

  for (const page of pages) {
    const source = await Bun.file(page).text();
    expect(source).toContain('import GithubButton from "$lib/components/ui/github-button/github-button.svelte";');
    expect(source).toContain("<GithubButton />");
    expect(source).not.toContain("https://github.com/uiautodev/uiautodev");
    expect(source).not.toContain("openExternalURL");
  }
});
