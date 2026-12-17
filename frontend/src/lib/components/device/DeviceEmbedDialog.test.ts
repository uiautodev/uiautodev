// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

const homePage = new URL("../../../routes/+page.svelte", import.meta.url);
const devicePage = new URL("../../../routes/device/[id]/+page.svelte", import.meta.url);
const embedPage = new URL("../../../routes/device/[id]/embed/+page.svelte", import.meta.url);
const screen = new URL("../scrcpy/screen.svelte", import.meta.url);

test("the device control page offers an embed entry without changing the device list", async () => {
  const source = await Bun.file(devicePage).text();
  expect(source).toContain('import DeviceEmbedDialog from "$lib/components/device/DeviceEmbedDialog.svelte";');
  expect(source).toContain("<DeviceEmbedDialog {deviceId} />");
  const list = await Bun.file(homePage).text();
  expect(list).not.toContain("DeviceEmbedDialog");
});

test("the embed dialog offers both modes and copies the iframe code", async () => {
  const source = await Bun.file(new URL("./DeviceEmbedDialog.svelte", import.meta.url)).text();
  expect(source).toContain("embedIframeCode");
  expect(source).toContain("embedUrl");
  expect(source).toContain("clipboard.copy(iframeCode)");
  expect(source).toContain('value: "readonly"');
  expect(source).toContain('value: "control"');
  // Every visible label comes from i18n, never a hardcoded language.
  for (const key of [
    "embed.open",
    "embed.dialogTitle",
    "embed.dialogDescription",
    "embed.mode",
    "embed.copy",
    "embed.preview",
    "embed.close",
  ]) {
    expect(source).toContain(`$t("${key}")`);
  }
});

test("embed dialog keys are translated in every locale", async () => {
  for (const locale of ["zh-CN", "en"]) {
    const messages = await Bun.file(new URL(`../../i18n/locales/${locale}.json`, import.meta.url)).json();
    for (const key of [
      "open",
      "dialogTitle",
      "dialogDescription",
      "mode",
      "modeReadonly",
      "modeReadonlyDesc",
      "modeControl",
      "modeControlDesc",
      "code",
      "copy",
      "copied",
      "copyFailed",
      "preview",
      "close",
    ]) {
      expect(messages.embed[key].length).toBeGreaterThan(0);
    }
  }
});

test("the embed page renders only the screen without header or toolbar", async () => {
  const source = await Bun.file(embedPage).text();
  const screenComponent = await Bun.file(screen).text();
  expect(screenComponent).toContain("showHeader = true");
  expect(screenComponent).toContain("{#if showHeader}");
  expect(screenComponent).toContain("{#if toolbarShown}");

  const screens = source.match(/<Screen(Android|Ios|Harmony|MyT|Demo)/g) ?? [];
  expect(screens.length).toBe(5);
  expect(source.match(/showToolbar=\{false\}/g)?.length).toBe(5);
  expect(source.match(/showHeader=\{false\}/g)?.length).toBe(5);
});
