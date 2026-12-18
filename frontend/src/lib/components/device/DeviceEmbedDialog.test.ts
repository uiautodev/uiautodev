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
  // The entry sits between the serial copy button and the remark editor.
  const copyButton = source.indexOf("<CopyButton class=\"shrink-0\" text={device?.props.serial ?? \"\"} />");
  const embedEntry = source.indexOf("<DeviceEmbedDialog {deviceId} />");
  const remark = source.indexOf("<DeviceRemark {deviceId} meta={device?.meta} onsaved={handleMetaSaved} />");
  expect(copyButton).toBeGreaterThanOrEqual(0);
  expect(embedEntry).toBeGreaterThan(copyButton);
  expect(embedEntry).toBeLessThan(remark);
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
  // The entry is an icon-only header button; its accessible label comes from i18n.
  expect(source).toContain('variant="ghost"');
  expect(source).toContain('size="icon"');
  expect(source).toContain('aria-label={$t("embed.open")}');
  expect(source).not.toContain(">{$t(\"embed.open\")}<");
  // The embed entry uses the Zen meditating-person logo instead of a generic grid icon.
  expect(source).toContain('import ZenIcon from "$lib/components/icons/zen.svelte";');
  expect(source).toContain("<ZenIcon />");
  expect(source).not.toContain("Frame");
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
