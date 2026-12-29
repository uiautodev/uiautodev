// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

test("the search box sits at the trigger and filters the option list", async () => {
  const source = await Bun.file(new URL("./Language.svelte", import.meta.url)).text();
  // The input is the popover trigger, so the search box never moves into the
  // floating content where it would cover the card above.
  expect(source).toContain("<Popover.Trigger>");
  expect(source).toContain("bind:ref={inputEl}");
  expect(source).toContain('role="combobox"');
  expect(source).toContain('placeholder={open ? $t("device.language.search")');
  // Selection must wait for a click: a touch drag that starts on an option has
  // to scroll the list instead of picking it.
  expect(source).toContain("onclick={() => choose(option.code)}");
  expect(source).not.toContain("onpointerdown={() => choose(");
  expect(source).not.toContain("Command.");
});

test("focusing the closed input selects the label so typing starts a search", async () => {
  const source = await Bun.file(new URL("./Language.svelte", import.meta.url)).text();
  expect(source).toContain("onfocus={(event) => event.currentTarget.select()}");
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
  for (const key of ["title", "current", "label", "placeholder", "search", "empty", "apply", "failed"]) {
    expect(zh.device.language[key]).toBeTruthy();
    expect(en.device.language[key]).toBeTruthy();
  }
});
