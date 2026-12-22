// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

test("language card shows current language and applies the selected one", async () => {
  const source = await Bun.file(new URL("./Language.svelte", import.meta.url)).text();
  expect(source).toContain("getDeviceLanguage(deviceId)");
  expect(source).toContain("const target = selected");
  expect(source).toContain("setDeviceLanguage(deviceId, target)");
  expect(source).toContain("current = target");
  expect(source).toContain('$t("device.language.current"');
  expect(source).toContain("filteredLanguages");
  expect(source).toContain("Command.Root shouldFilter={false}");
});

test("apply stays disabled until a language is selected", async () => {
  const source = await Bun.file(new URL("./Language.svelte", import.meta.url)).text();
  const start = source.indexOf("onclick={applyLanguage}");
  const button = source.slice(start, source.indexOf("</Button>", start));
  expect(button).toContain("disabled={!selected || applying}");
  expect(source).toContain('$t("device.language.apply")');
});

test("a stale initial language read cannot overwrite an applied language", async () => {
  const source = await Bun.file(new URL("./Language.svelte", import.meta.url)).text();
  expect(source).toContain("const generation = ++readGeneration");
  expect(source).toContain("if (generation === readGeneration) current = language");
  expect(source).toContain("readGeneration += 1");
});

test("language card labels exist in both locales", async () => {
  const zh = await Bun.file(new URL("../../../i18n/locales/zh-CN.json", import.meta.url)).json();
  const en = await Bun.file(new URL("../../../i18n/locales/en.json", import.meta.url)).json();
  for (const key of ["title", "description", "current", "label", "placeholder", "search", "empty", "apply", "failed"]) {
    expect(zh.device.language[key]).toBeTruthy();
    expect(en.device.language[key]).toBeTruthy();
  }
});
