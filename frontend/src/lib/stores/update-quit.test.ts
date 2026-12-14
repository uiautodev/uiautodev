// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

const storeSource = await Bun.file(new URL("./update.svelte.ts", import.meta.url)).text();

function quitBody(): string {
  const start = storeSource.indexOf("async quit(");
  expect(start).toBeGreaterThan(-1);
  const end = storeSource.indexOf("\n  }\n", start);
  expect(end).toBeGreaterThan(start);
  return storeSource.slice(start, end);
}

function waitBody(): string {
  const start = storeSource.indexOf("async #waitForServerRestart(");
  expect(start).toBeGreaterThan(-1);
  const end = storeSource.indexOf("\n  }\n", start);
  expect(end).toBeGreaterThan(start);
  return storeSource.slice(start, end);
}

test("quitting a server keeps following the supervisor restart", () => {
  const body = quitBody();

  expect(body).toContain("await quitServer(token)");
  expect(body).toContain("this.quitRequested = true");
  expect(body).toContain("this.restarting = true");
  expect(body).toContain("void this.#waitForServerRestart(previousVersion)");
});

test("the server restart polls the cached version endpoint and reloads when done", () => {
  const body = waitBody();

  expect(storeSource).toContain("const SERVER_RESTART_PROBE_ATTEMPTS");
  expect(storeSource).toContain("const SERVER_PROBE_TIMEOUT_MS");
  expect(body).toContain("await getLatestVersion(controller.signal)");
  expect(body).toContain("if (serverRestartFinished(info, previousVersion))");
  expect(body).toContain("location.reload()");
});

test("a server that never comes back reports a timeout instead of waiting forever", () => {
  const body = waitBody();

  expect(body).toContain("this.restarting = false");
  expect(body).toContain('this.error = get(t)("config.update.serverRestartTimeout")');
});

test("a timed out wait clears the requested state so the quit button can be retried", () => {
  const body = waitBody();

  expect(body).toContain("this.quitRequested = false");
});

test("the restart messages are translated in every locale", async () => {
  for (const locale of ["zh-CN", "en"]) {
    const messages = await Bun.file(new URL(`../i18n/locales/${locale}.json`, import.meta.url)).json();
    for (const key of ["serverRestarting", "serverRestartTimeout"]) {
      expect(messages.config.update[key].length).toBeGreaterThan(0);
    }
  }
});
