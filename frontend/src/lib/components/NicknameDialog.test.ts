// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

const componentSource = await Bun.file(new URL("./NicknameDialog.svelte", import.meta.url)).text();
const layoutSource = await Bun.file(new URL("../../routes/+layout.svelte", import.meta.url)).text();

test("the gate cannot be dismissed with Escape or an outside click", () => {
  expect(componentSource).toContain('escapeKeydownBehavior="ignore"');
  expect(componentSource).toContain('interactOutsideBehavior="ignore"');
});

test("a failed save clears the saving flag so the user can retry", () => {
  const submit = componentSource.slice(componentSource.indexOf("async function submit()"));
  const catchBlock = submit.slice(submit.indexOf("catch (e)"), submit.indexOf("finally"));

  expect(catchBlock.length).toBeGreaterThan(0);
  expect(componentSource).toContain('error = $t("me.nickname.failed")');
  expect(componentSource).toContain('role="alert"');
  expect(submit).toContain("saving = false");
  expect(submit).toContain("if (saving || !trimmed) return;");
});

test("the layout bounds the /me wait and distinguishes read-only embeds", () => {
  expect(layoutSource).toContain("waitForIdentity(identityStore.ensure())");
  expect(layoutSource).toContain("parseEmbedParams(page.url.searchParams)");
  expect(layoutSource).toContain("nicknameGateRequired({");
  expect(layoutSource).toContain("<NicknameDialog open={nicknameRequired} />");
});
