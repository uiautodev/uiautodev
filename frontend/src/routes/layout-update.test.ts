// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

const storeSource = await Bun.file(new URL("../lib/stores/update.svelte.ts", import.meta.url)).text();
const layoutSource = await Bun.file(new URL("./+layout.svelte", import.meta.url)).text();

function autoCheckBody(): string {
  const start = storeSource.indexOf("async autoCheck(");
  expect(start).toBeGreaterThan(-1);
  const end = storeSource.indexOf("\n  }\n", start);
  expect(end).toBeGreaterThan(start);
  return storeSource.slice(start, end);
}

function focusRegistrationBlock(): string {
  const start = layoutSource.indexOf("unsubscribeEvents.push(");
  expect(start).toBeGreaterThan(-1);
  const end = layoutSource.indexOf("\n        );", start);
  expect(end).toBeGreaterThan(start);
  return layoutSource.slice(start, end);
}

test("autoCheck reads the uncached update info and clears a stale error", () => {
  const body = autoCheckBody();

  expect(body).toContain("getUpdateInfo(controller.signal)");
  expect(body).toContain("this.info = info");
  expect(body).toContain("this.latestVersion = info.latest");
  expect(body).toContain("this.available = info.available");
  expect(body).toContain('this.error = ""');
});

test("autoCheck is skipped while a check or install is already running", () => {
  expect(autoCheckBody()).toContain("if (this.checking || this.installing) return;");
});

test("autoCheck aborts a hanging request after a short timeout", () => {
  const body = autoCheckBody();

  expect(storeSource).toContain("const AUTO_CHECK_TIMEOUT_MS");
  expect(body).toContain("new AbortController()");
  expect(body).toContain("setTimeout(() => controller.abort(), AUTO_CHECK_TIMEOUT_MS)");
  expect(body).toContain("clearTimeout(timeout)");
});

test("window focus checks are throttled unless explicitly forced", () => {
  const body = autoCheckBody();

  expect(storeSource).toContain("const AUTO_CHECK_THROTTLE_MS");
  expect(body).toContain("async autoCheck(force = false)");
  expect(body).toContain("if (!force && now - this.#lastAutoCheck < AUTO_CHECK_THROTTLE_MS) return;");
});

test("a failed automatic check keeps the previous state and falls back to the cached check", () => {
  const body = autoCheckBody();
  const catchBlock = body.match(/catch \{[\s\S]*?\} finally/)?.[0] ?? "";

  expect(catchBlock.length).toBeGreaterThan(0);
  expect(catchBlock).not.toContain("this.error");
  expect(catchBlock).not.toContain("this.info = null");
  expect(body).toContain("if (failed) await this.checkVersion();");
});

test("the desktop build force-checks on launch while the web build keeps the cached check", () => {
  expect(layoutSource).toMatch(
    /if \(isWailsEnv\(\)\) \{\s*void updateStore\.autoCheck\(true\);\s*\} else \{\s*updateStore\.checkVersion\(\);\s*\}/,
  );
});

test("the window focus handler is registered through the unsubscribe list", () => {
  const block = focusRegistrationBlock();
  const handler = block.match(/Events\.On\("common:WindowFocus",[\s\S]*?\}\),/)?.[0] ?? "";

  expect(handler).toContain("void updateStore.autoCheck()");
  // Exactly one handler exists, and it sits inside the push() that the
  // unmount cleanup iterates over.
  expect(layoutSource.match(/Events\.On\("common:WindowFocus"/g)?.length).toBe(1);
});
