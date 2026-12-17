// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

const pageSource = new URL("../../../routes/device/[id]/+page.svelte", import.meta.url);

test("the device page back button does a full page navigation to home", async () => {
  const source = await Bun.file(pageSource).text();
  const start = source.indexOf("function goBack() {");
  expect(start).toBeGreaterThan(-1);
  const end = source.indexOf("\n  }", start);
  expect(end).toBeGreaterThan(start);
  const body = source.slice(start, end);

  expect(body).toContain('window.location.href = "/"');
  expect(body).not.toContain("location.replace");
  expect(body).not.toContain("replaceState");
  expect(body).not.toContain("goto(");
});
