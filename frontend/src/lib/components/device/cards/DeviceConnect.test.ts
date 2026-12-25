// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

test("device connect card builds the command from the connect API", async () => {
  const source = await Bun.file(new URL("./DeviceConnect.svelte", import.meta.url)).text();
  expect(source).toContain('import { getDeviceConnect } from "$lib/api/api";');
  expect(source).toContain("await getDeviceConnect(deviceId)");
  // adb and WDA/devicekit endpoints are rendered by the shared helper.
  expect(source).toContain('import { connectCommand } from "./connect-support";');
  expect(source).toContain("connectCommand(info)");
  expect(source).toContain("<CopyButton text={command}");
});

test("device connect card never releases the device", async () => {
  const source = await Bun.file(new URL("./DeviceConnect.svelte", import.meta.url)).text();
  // DELETE /connect releases the whole presence session, so the card must
  // only read the endpoint and let the device page own the lifecycle.
  expect(source).not.toContain("api.delete");
  expect(source).not.toContain("releaseConnect");
});

test("device connect card only opens the bridge for an active controlling tab", async () => {
  const source = await Bun.file(new URL("./DeviceConnect.svelte", import.meta.url)).text();
  expect(source).toContain("if (!active || readOnly || !deviceId || requestedFor === deviceId) return;");
  expect(source).not.toContain("onMount(() =>");
});

test("device connect labels exist in both locales", async () => {
  const zh = await Bun.file(new URL("../../../i18n/locales/zh-CN.json", import.meta.url)).json();
  const en = await Bun.file(new URL("../../../i18n/locales/en.json", import.meta.url)).json();
  for (const key of ["title", "description", "iosDescription", "loading", "failed", "retry", "refresh", "readonly"]) {
    expect(zh.device.connect[key]).toBeTruthy();
    expect(en.device.connect[key]).toBeTruthy();
  }
});
