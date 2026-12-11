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
  expect(source).toContain('title={$t("plugin.marketOfficialLink")}');
  expect(source).toContain('aria-label={$t("plugin.marketOfficialLink")}');
  expect(source).not.toContain("marketSourceConfigHint");
});

test("market source i18n keys match in every locale", async () => {
  for (const locale of ["zh-CN", "en"]) {
    const messages = await Bun.file(new URL(`../../i18n/locales/${locale}.json`, import.meta.url)).json();
    const plugin = messages.plugin;

    expect(plugin.marketOfficialLink.length).toBeGreaterThan(0);
    expect(plugin.marketSourceConfigHint).toBeUndefined();
    expect(plugin.marketSourceLabel).toBeUndefined();
    expect(plugin.marketSourceSave).toBeUndefined();
  }
});

test("market account panel uses the device login flow", async () => {
  const source = await Bun.file(new URL("./MarketAccountPanel.svelte", import.meta.url)).text();

  expect(source).toContain("startMarketLogin");
  expect(source).toContain("getMarketLoginStatus");
  expect(source).toContain("logoutMarketAccount");
  expect(source).toContain("navigateLoginWindow(");
  expect(source).toContain("started.verification_uri_complete");
  expect(source).toContain("openExternalURL");
  expect(source).toContain('window.open("", "_blank")');
  expect(source).toContain('$t("plugin.marketLoginWaiting")');
});

test("market settings use the tested install and login flow helpers", async () => {
  const source = await Bun.file(new URL("./PluginMarketSettings.svelte", import.meta.url)).text();
  const panel = await Bun.file(new URL("./MarketAccountPanel.svelte", import.meta.url)).text();

  expect(source).toContain("MarketAccountPanel");
  expect(source).toContain("planMarketInstall");
  expect(source).toContain("classifyMarketInstallError");
  expect(source).toContain('$t("plugin.marketOwned")');
  expect(source).toContain('$t("plugin.marketFree")');
  expect(panel).toContain("marketLoginEvent");
});

test("market account i18n keys match in every locale", async () => {
  const keys = [
    "marketAccountLogin",
    "marketAccountLoggedOut",
    "marketAccountLoginHint",
    "marketAccountLogout",
    "marketAccountRefresh",
    "marketAccountLoadFailed",
    "marketPoints",
    "marketTopUp",
    "marketLoginWaiting",
    "marketLoginWaitingHint",
    "marketCopyCode",
    "marketOpenBrowser",
    "marketCancel",
    "marketLoginExpired",
    "marketLoginFailed",
    "marketLoginRequired",
    "marketPointsInsufficient",
    "marketPointsInsufficientNoBalance",
    "marketFree",
    "marketOwned",
    "marketPrice",
    "marketPriceHint",
  ];
  for (const locale of ["zh-CN", "en"]) {
    const messages = await Bun.file(new URL(`../../i18n/locales/${locale}.json`, import.meta.url)).json();
    for (const key of keys) {
      expect(typeof messages.plugin[key]).toBe("string");
      expect(messages.plugin[key].length).toBeGreaterThan(0);
    }
  }
});
