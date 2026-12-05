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

test("autoCheck reads the uncached update info and refreshes the badge state", () => {
  const body = autoCheckBody();

  expect(body).toContain("getUpdateInfo()");
  expect(body).toContain("this.info = info");
  expect(body).toContain("this.latestVersion = info.latest");
  expect(body).toContain("this.available = info.available");
});

test("autoCheck is skipped while a check or install is already running", () => {
  expect(autoCheckBody()).toContain("if (this.checking || this.installing) return;");
});

test("a failed automatic check keeps the previous state without surfacing an error", () => {
  const body = autoCheckBody();
  const catchBlock = body.match(/catch \{[\s\S]*?\} finally/)?.[0] ?? "";

  expect(catchBlock.length).toBeGreaterThan(0);
  expect(catchBlock).not.toContain("this.error");
  expect(catchBlock).not.toContain("this.info = null");
  expect(body).toContain("this.checking = false");
});

test("the desktop build auto-checks on launch while the web build keeps the cached check", () => {
  expect(layoutSource).toMatch(
    /if \(isWailsEnv\(\)\) \{\s*void updateStore\.autoCheck\(\);\s*\} else \{\s*updateStore\.checkVersion\(\);\s*\}/,
  );
});

test("returning to the foreground triggers another automatic check", () => {
  const handler = layoutSource.match(/Events\.On\("common:WindowFocus",[\s\S]*?\}\),/)?.[0] ?? "";

  expect(handler).toContain("void updateStore.autoCheck()");
  // The handler must be part of the registered subscriptions so it is removed
  // when the layout unmounts.
  expect(layoutSource).toContain("for (const unsubscribe of unsubscribeEvents) unsubscribe();");
});
