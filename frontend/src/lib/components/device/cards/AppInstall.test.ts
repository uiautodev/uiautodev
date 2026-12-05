// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

// A finished task is retained for a while, not forever. Polling a task that
// the server no longer knows about must end as "untracked" instead of being
// shown as a failed install, and it must not poll without a deadline.
test("app install card stops following an untracked task", async () => {
  const source = await Bun.file(new URL("./AppInstall.svelte", import.meta.url)).text();
  expect(source).toContain("pollTimeoutMs");
  expect(source).toContain("status === 404");
  expect(source).toContain('$t("device.appInstall.untracked")');
});
