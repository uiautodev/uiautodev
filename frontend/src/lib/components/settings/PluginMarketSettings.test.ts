// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

// The market source is configured in config.json only. The settings page must
// not offer a way to save it, but the official market stays reachable.
test("PluginMarketSettings no longer edits the market source", async () => {
  const source = await Bun.file(new URL("./PluginMarketSettings.svelte", import.meta.url)).text();

  expect(source).not.toContain("setMarketSource");
  expect(source).not.toContain("market-source");
  expect(source).not.toContain("marketSourceLabel");
  expect(source).not.toContain("marketSourceSave");
});

test("PluginMarketSettings links to the official market through openExternalURL", async () => {
  const source = await Bun.file(new URL("./PluginMarketSettings.svelte", import.meta.url)).text();

  expect(source).toContain('import { openExternalURL } from "$lib/compat";');
  expect(source).toContain("openExternalURL(marketSource.default_url)");
  expect(source).toContain("onclick={openOfficialMarket}");
  expect(source).toContain('$t("plugin.marketOfficialLink")');
  expect(source).toContain('$t("plugin.marketSourceConfigHint")');
});

test("market source i18n keys match in every locale", async () => {
  for (const locale of ["zh-CN", "en"]) {
    const messages = await Bun.file(new URL(`../../i18n/locales/${locale}.json`, import.meta.url)).json();
    const plugin = messages.plugin;

    expect(plugin.marketOfficialLink.length).toBeGreaterThan(0);
    expect(plugin.marketSourceConfigHint).toContain("plugin_market_source");
    expect(plugin.marketSourceConfigHint).toContain("config.json");
    expect(plugin.marketSourceLabel).toBeUndefined();
    expect(plugin.marketSourceSave).toBeUndefined();
  }
});
