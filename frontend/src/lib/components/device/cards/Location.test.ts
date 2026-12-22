// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

test("location card tiles country presets and applies them immediately", async () => {
  const source = await Bun.file(new URL("./Location.svelte", import.meta.url)).text();
  expect(source).toContain("LOCATION_PRESETS");
  expect(source).toContain("grid grid-cols-3");
  expect(source).toContain("onclick={() => applyPreset(preset)}");
  expect(source).toContain("await applyCoordinates(preset.latitude, preset.longitude)");
});

test("manual coordinates and set button share one non-truncating row", async () => {
  const source = await Bun.file(new URL("./Location.svelte", import.meta.url)).text();
  expect(source).toContain("flex items-end gap-2");
  expect(source).toContain("min-w-0 flex-1");
  expect(source).toContain("shrink-0");
  expect(source).not.toContain("truncate");
  const en = await Bun.file(new URL("../../../i18n/locales/en.json", import.meta.url)).json();
  expect(en.device.location.set.length).toBeLessThanOrEqual(4);
});

test("clear is hidden on platforms without a clear command", async () => {
  const source = await Bun.file(new URL("./Location.svelte", import.meta.url)).text();
  expect(source).toContain("supportsLocationClear(platform, deviceType)");
  expect(source).toContain("{#if canClear}");
});

test("location preset labels exist in both locales", async () => {
  const zh = await Bun.file(new URL("../../../i18n/locales/zh-CN.json", import.meta.url)).json();
  const en = await Bun.file(new URL("../../../i18n/locales/en.json", import.meta.url)).json();
  for (const id of ["brazil", "mexico", "usa", "china", "australia", "uk"]) {
    expect(zh.device.location.presets[id]).toBeTruthy();
    expect(en.device.location.presets[id]).toBeTruthy();
  }
});
