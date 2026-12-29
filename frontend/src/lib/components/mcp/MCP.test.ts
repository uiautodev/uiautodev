// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

// The tool list is long enough to push the client configuration below the
// fold, so it starts collapsed behind a clickable header and renders as a
// table instead of one long list.
test("available tools are collapsed by default behind a trigger", async () => {
  const source = await Bun.file(new URL("./MCP.svelte", import.meta.url)).text();

  expect(source).toContain('import * as Collapsible from "$lib/components/ui/collapsible/index.js";');
  expect(source).toContain("let toolsOpen = $state(false);");
  expect(source).toContain("<Collapsible.Root bind:open={toolsOpen}");
  expect(source).toContain("<Collapsible.Trigger");
  expect(source).toContain("<Collapsible.Content>");
  expect(source).toContain('{$t("mcp.availableTools")}');
});

test("tools render in a scrollable table with a name and description column", async () => {
  const source = await Bun.file(new URL("./MCP.svelte", import.meta.url)).text();

  expect(source).toContain('class="mt-2 overflow-x-auto rounded-md border border-border"');
  // The owner asked to drop the outer bordered card so the table spans the
  // section width instead of sitting inside a second, redundant border.
  expect(source).not.toContain("rounded-lg border border-border bg-background p-4");
  expect(source).toContain('<table class="w-full text-sm">');
  expect(source).toContain('{$t("mcp.toolName")}');
  expect(source).toContain('{$t("mcp.toolDescription")}');
  expect(source).toContain("font-mono text-xs font-medium text-foreground");
  expect(source).toContain("text-xs text-muted-foreground");
  expect(source).toContain('{$t("mcp.noTools")}');
  // The owner asked for a table, not the earlier grid layout.
  expect(source).not.toContain("grid-cols");
});

test("a failed tool request is not reported as an empty list", async () => {
  const source = await Bun.file(new URL("./MCP.svelte", import.meta.url)).text();

  expect(source).toContain("let toolsLoaded = $state(false);");
  expect(source).toContain("let toolsError = $state(false);");
  expect(source).toContain("toolsLoaded = true;");
  expect(source).toContain("toolsError = true;");
  // Error and loading branches must be checked before the empty-list branch,
  // otherwise a failed request renders the misleading "no tools" text.
  const errorAt = source.indexOf("{#if toolsError}");
  const loadingAt = source.indexOf("{:else if !toolsLoaded}");
  const emptyAt = source.indexOf("{:else if tools.length === 0}");
  expect(errorAt).toBeGreaterThan(0);
  expect(loadingAt).toBeGreaterThan(errorAt);
  expect(emptyAt).toBeGreaterThan(loadingAt);
  expect(source).toContain('{$t("mcp.toolsLoadFailed")}');
  expect(source).toContain('{$t("mcp.toolsLoading")}');
});

test("mcp tool strings are translated in every locale", async () => {
  for (const locale of ["zh-CN", "en"]) {
    const messages = await Bun.file(new URL(`../../i18n/locales/${locale}.json`, import.meta.url)).json();
    expect(messages.mcp.availableTools.length).toBeGreaterThan(0);
    expect(messages.mcp.toolCount).toContain("{count");
    if (locale === "en") {
      // ICU plural: a single tool must not render as "1 tools".
      expect(messages.mcp.toolCount).toContain("one {# tool}");
    }
    expect(messages.mcp.noTools.length).toBeGreaterThan(0);
    expect(messages.mcp.toolsLoading.length).toBeGreaterThan(0);
    expect(messages.mcp.toolsLoadFailed.length).toBeGreaterThan(0);
    expect(messages.mcp.toolName.length).toBeGreaterThan(0);
    expect(messages.mcp.toolDescription.length).toBeGreaterThan(0);
  }
});

test("logged-in users use their own token on the MCP page", async () => {
  const source = await Bun.file(new URL("./MCP.svelte", import.meta.url)).text();

  expect(source).toContain('import { identityStore } from "$lib/stores/identity.svelte";');
  expect(source).toContain("const me = await identityStore.ensure();");
  expect(source).toContain("if (me && !me.anonymous && me.token) {");
  expect(source).toContain("mcpToken = me.token;");
});

test("the stdio tab exposes the npx command and config snippet", async () => {
  const source = await Bun.file(new URL("./MCP.svelte", import.meta.url)).text();
  expect(source).toContain('const stdioNpmCommand = "npx -y uiautodev mcp";');
  expect(source).toContain('command: "npx", args: ["-y", "uiautodev", "mcp"]');
  expect(source).toContain('<Tabs.Content value="stdio">');
  expect(source).toContain('{$t("mcp.stdioHint")}');
  for (const locale of ["zh-CN", "en"]) {
    const messages = await Bun.file(new URL(`../../i18n/locales/${locale}.json`, import.meta.url)).json();
    expect(messages.mcp.stdioHint.length).toBeGreaterThan(0);
  }
});

test("anonymous visitors are told the HTTP transports need a login or token", async () => {
  const source = await Bun.file(new URL("./MCP.svelte", import.meta.url)).text();
  expect(source).toContain("const anonymousViewer = $derived(identityStore.me?.anonymous === true);");
  expect(source).toContain('{$t("mcp.anonymousHint")}');
  for (const locale of ["zh-CN", "en"]) {
    const messages = await Bun.file(new URL(`../../i18n/locales/${locale}.json`, import.meta.url)).json();
    expect(messages.mcp.anonymousHint).toContain("HTTP/SSE");
    expect(messages.mcp.cardNoTokenHint).toContain("stdio");
  }
});
