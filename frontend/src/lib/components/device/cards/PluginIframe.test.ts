// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

// The plugin API exposes appInstall and appTask beside the other app methods;
// keep the host dispatch and the runtime bridge in sync.
test("plugin iframe dispatches appInstall and appTask", async () => {
  const source = await Bun.file(new URL("./PluginIframe.svelte", import.meta.url)).text();
  expect(source).toContain('case "appInstall"');
  expect(source).toContain("installDeviceAppFromURL(deviceId, url)");
  expect(source).toContain('case "appTask"');
  expect(source).toContain("getTask(taskId)");
  expect(source).toContain("appTask belongs to another device");
});

test("plugin runtime exposes appInstall and appTask", async () => {
  const source = await Bun.file(
    new URL("../../../../../../webserver/plugin_runtime.js", import.meta.url),
  ).text();
  expect(source).toContain("appInstall(url)");
  expect(source).toContain('_call("appInstall", url)');
  expect(source).toContain("appTask(taskId)");
  expect(source).toContain('_call("appTask", taskId)');
});

test("plugin iframe dispatches appUninstall", async () => {
  const source = await Bun.file(new URL("./PluginIframe.svelte", import.meta.url)).text();
  expect(source).toContain('case "appUninstall"');
  expect(source).toContain("uninstallDeviceApp(deviceId, appId)");
});

test("plugin runtime exposes appUninstall", async () => {
  const source = await Bun.file(
    new URL("../../../../../../webserver/plugin_runtime.js", import.meta.url),
  ).text();
  expect(source).toContain("appUninstall(appId)");
  expect(source).toContain('_call("appUninstall", appId)');
});
