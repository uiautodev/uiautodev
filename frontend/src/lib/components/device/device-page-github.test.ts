// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

const pageSource = new URL("../../../routes/device/[id]/+page.svelte", import.meta.url);

function enclosingOpeningTag(source: string, marker: string): string {
  const before = source.slice(0, source.indexOf(marker));
  const tags = /<(\/?)(div|span|section|header)\b[^>]*>/g;
  const stack: string[] = [];
  let match: RegExpExecArray | null;
  while ((match = tags.exec(before))) {
    if (match[1] === "/") stack.pop();
    else stack.push(match[0]);
  }
  return stack.at(-1) ?? "";
}

// The device page has its own header instead of the shared AppHeader. Both must
// compose the same button rather than duplicating the URL, tooltip and label.
test("device page uses the shared GitHub button", async () => {
  const source = await Bun.file(pageSource).text();

  expect(source).toContain('import GithubButton from "$lib/components/ui/github-button/github-button.svelte";');
  expect(source).toContain("<GithubButton />");
  expect(source).not.toContain("https://github.com/uiautodev/uiautodev");
  expect(source).not.toContain("openExternalURL");
});

test("the GitHub entry sits at the far right of the device header", async () => {
  const source = await Bun.file(pageSource).text();

  // The screenshot in the issue points at the trailing controls (language,
  // layout, theme); the GitHub icon must follow them.
  const themeToggle = source.indexOf("<ThemeToggle />");
  expect(themeToggle).toBeGreaterThanOrEqual(0);
  const githubEntry = source.indexOf("<GithubButton />");
  expect(githubEntry).toBeGreaterThan(themeToggle);

  // It stays visible on narrow screens, unlike the controls hidden below sm.
  // Check the immediate container and the markup between the theme toggle and
  // the button, so wrapping it in `hidden sm:flex` fails the test.
  const between = source.slice(themeToggle, githubEntry);
  expect(between).not.toContain("hidden");
  expect(enclosingOpeningTag(source, "<GithubButton />")).not.toContain("hidden");
});
