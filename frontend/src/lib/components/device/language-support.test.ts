// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import { DEVICE_LANGUAGES, supportsDeviceLanguage } from "./language-support";

test("Android emulators support changing the system language", () => {
  expect(supportsDeviceLanguage("android", "a-emulator-5554", {})).toBe(true);
  expect(supportsDeviceLanguage("android", "a-abc", { serial: "emulator-5556" })).toBe(true);
  expect(supportsDeviceLanguage("android", "a-abc", { emulator: true })).toBe(true);
  expect(supportsDeviceLanguage("android", "r-7f3a9c21-a-emulator-5554", {})).toBe(true);
});

test("iOS simulators support changing the system language", () => {
  expect(supportsDeviceLanguage("ios", "i-18D3CC49-93D4-404A-9213-2B3799F38DF0", { simulator: true })).toBe(true);
});

test("Huawei CPH cloudphones support changing the system language", () => {
  expect(
    supportsDeviceLanguage("android", "a-hk.pongletter.com:45589", { serial: "hk.pongletter.com:45589", emulator: false }, "cloudphone"),
  ).toBe(true);
});

test("physical devices, vphone and other platforms do not support language settings", () => {
  expect(supportsDeviceLanguage("ios", "i-00008110-000A1C2E0A88801E", {})).toBe(false);
  expect(supportsDeviceLanguage("ios", "i-0000FE01-9F706D2A0802C953", { vphone: true })).toBe(false);
  expect(supportsDeviceLanguage("android", "a-R58M12345", { serial: "R58M12345" })).toBe(false);
  expect(supportsDeviceLanguage("harmony", "h-123", {})).toBe(false);
  expect(supportsDeviceLanguage("myt", "m-192.168.10.200:cloud1", {})).toBe(false);
  expect(supportsDeviceLanguage("android", "m-192.168.10.200:cloud1", {}, "myt")).toBe(false);
  expect(supportsDeviceLanguage("demo", "d-demo", {})).toBe(false);
});

test("common languages include the example searches and translations", async () => {
  const codes = DEVICE_LANGUAGES.map((option) => option.code);
  expect(codes).toContain("en-US");
  expect(codes).toContain("fr-FR");
  expect(codes).toContain("fr-CA");

  const zh = await Bun.file(new URL("../../i18n/locales/zh-CN.json", import.meta.url)).json();
  const en = await Bun.file(new URL("../../i18n/locales/en.json", import.meta.url)).json();
  for (const option of DEVICE_LANGUAGES) {
    const name = option.labelKey.split(".").pop();
    expect(en.device.language.options[name]).toBeTruthy();
    expect(zh.device.language.options[name]).toBeTruthy();
  }
});
