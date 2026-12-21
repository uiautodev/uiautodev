// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

test("clipboard card renders read, label, textarea and set in order", async () => {
  const source = await Bun.file(new URL("./Clipboard.svelte", import.meta.url)).text();
  const read = source.indexOf('$t("device.clipboard.read")');
  const label = source.indexOf('$t("device.clipboard.label")');
  const textarea = source.indexOf("<Textarea");
  const write = source.indexOf('$t("device.clipboard.write")');
  expect(read).toBeGreaterThan(-1);
  expect(label).toBeGreaterThan(read);
  expect(textarea).toBeGreaterThan(label);
  expect(write).toBeGreaterThan(textarea);
  expect(source).toContain('for="device-clipboard-text"');
  expect(source).toContain('id="device-clipboard-text"');
});

test("set clipboard stays disabled until there is content", async () => {
  const source = await Bun.file(new URL("./Clipboard.svelte", import.meta.url)).text();
  expect(source).toContain("disabled={loading || !deviceId || (!text && !image)}");
  expect(source).toContain('variant="secondary"');
});

test("clipboard keeps image and copy-to-computer actions", async () => {
  const source = await Bun.file(new URL("./Clipboard.svelte", import.meta.url)).text();
  expect(source).toContain('$t("device.clipboard.chooseImage")');
  expect(source).toContain('$t("device.clipboard.copy")');
  expect(source).toContain("copyToHost");
  expect(source).toContain("supportsImages");
});

test("clipboard labels exist in both locales", async () => {
  const zh = await Bun.file(new URL("../../../i18n/locales/zh-CN.json", import.meta.url)).json();
  const en = await Bun.file(new URL("../../../i18n/locales/en.json", import.meta.url)).json();
  for (const key of ["title", "label", "read", "write", "copy", "chooseImage"]) {
    expect(zh.device.clipboard[key]).toBeTruthy();
    expect(en.device.clipboard[key]).toBeTruthy();
  }
});
