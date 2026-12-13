// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

// The plugin API adds appInstall beside the other app methods; keep the host
// dispatch and the runtime bridge in sync.
test("plugin iframe dispatches appInstall", async () => {
  const source = await Bun.file(new URL("./PluginIframe.svelte", import.meta.url)).text();
  expect(source).toContain('case "appInstall"');
  expect(source).toContain("installDeviceAppFromURL(deviceId, url)");
  expect(source).toContain("waitForAppInstall");
});

test("plugin runtime exposes appInstall", async () => {
  const source = await Bun.file(
    new URL("../../../../../../webserver/plugin_runtime.js", import.meta.url),
  ).text();
  expect(source).toContain("appInstall(url)");
  expect(source).toContain('_call("appInstall", url)');
});
