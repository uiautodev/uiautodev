// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

test("harmony wireless dialog uses the wireless API", async () => {
  const source = await Bun.file(new URL("./HarmonyWirelessDialog.svelte", import.meta.url)).text();
  expect(source).toContain("listHarmonyWirelessTargets");
  expect(source).toContain("connectHarmonyWireless");
  expect(source).toContain("disconnectHarmonyWireless");
  expect(source).toContain("<Dialog.Root bind:open>");
});

test("home page shows the wireless entry only on the harmony tab", async () => {
  const source = await Bun.file(new URL("../../../routes/+page.svelte", import.meta.url)).text();
  expect(source).toContain('{#if platformFilter === "harmony"}');
  expect(source).toContain("HarmonyWirelessDialog");
  expect(source).toContain("harmonyWirelessOpen");
});

test("harmony wireless labels exist in both locales", async () => {
  const zh = await Bun.file(new URL("../../i18n/locales/zh-CN.json", import.meta.url)).json();
  const en = await Bun.file(new URL("../../i18n/locales/en.json", import.meta.url)).json();
  const keys = [
    "button",
    "title",
    "description",
    "addressPlaceholder",
    "connect",
    "connecting",
    "connectFailed",
    "saved",
    "empty",
    "connected",
    "disconnected",
    "disconnect",
    "disconnecting",
    "disconnectFailed",
    "loadFailed",
  ];
  for (const key of keys) {
    expect(zh.home.harmonyWireless[key]).toBeTruthy();
    expect(en.home.harmonyWireless[key]).toBeTruthy();
  }
});
