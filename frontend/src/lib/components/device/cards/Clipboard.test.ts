// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

test("clipboard card renders read, textarea with placeholder and set in order", async () => {
  const source = await Bun.file(new URL("./Clipboard.svelte", import.meta.url)).text();
  const read = source.indexOf('$t("device.clipboard.read")');
  const textarea = source.indexOf("<Textarea");
  const write = source.indexOf('$t("device.clipboard.write")');
  expect(read).toBeGreaterThan(-1);
  expect(textarea).toBeGreaterThan(read);
  expect(write).toBeGreaterThan(textarea);
  expect(source).toContain('placeholder={$t("device.clipboard.placeholder")}');
  expect(source).not.toContain("<label");
});

test("set clipboard stays disabled until there is content", async () => {
  const source = await Bun.file(new URL("./Clipboard.svelte", import.meta.url)).text();
  const start = source.indexOf("onclick={writeToDevice}");
  const writeButton = source.slice(start, source.indexOf("</Button>", start));
  expect(writeButton).toContain('$t("device.clipboard.write")');
  expect(writeButton).toContain("disabled={loading || !deviceId || (!text && !image)}");
});

test("clipboard keeps image actions without copying to the computer", async () => {
  const source = await Bun.file(new URL("./Clipboard.svelte", import.meta.url)).text();
  expect(source).toContain('$t("device.clipboard.chooseImage")');
  expect(source).toContain("supportsImages");
  expect(source).not.toContain('$t("device.clipboard.copy")');
  expect(source).not.toContain("copyToHost");
  expect(source).not.toContain("readSuccess");
  expect(source).not.toContain("readImageSuccess");
});

test("clipboard labels exist in both locales", async () => {
  const zh = await Bun.file(new URL("../../../i18n/locales/zh-CN.json", import.meta.url)).json();
  const en = await Bun.file(new URL("../../../i18n/locales/en.json", import.meta.url)).json();
  for (const key of ["title", "placeholder", "read", "write", "chooseImage"]) {
    expect(zh.device.clipboard[key]).toBeTruthy();
    expect(en.device.clipboard[key]).toBeTruthy();
  }
});
