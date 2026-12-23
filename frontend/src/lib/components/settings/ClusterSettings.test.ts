// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

test("ClusterSettings edits the node name for both modes", async () => {
  const source = await Bun.file(new URL("./ClusterSettings.svelte", import.meta.url)).text();

  expect(source).toContain('bind:value={editName}');
  expect(source).toContain('id="cluster-edit-name"');
  expect(source).toContain("const updates: ClusterSlaveUpdate = { name: trimmedName }");
  expect(source).toContain("await updateClusterSlave(token, editSlave.id, updates)");
  expect(source).toContain('editSlave?.mode === "direct"');
  expect(source).toContain("openEdit(slave)");
});

test("cluster edit strings exist in every locale", async () => {
  const zh = await Bun.file(new URL("../../i18n/locales/zh-CN.json", import.meta.url)).json();
  const en = await Bun.file(new URL("../../i18n/locales/en.json", import.meta.url)).json();
  for (const messages of [zh, en]) {
    expect(messages.cluster.editTitle.length).toBeGreaterThan(0);
    expect(messages.cluster.editDirectDesc.length).toBeGreaterThan(0);
    expect(messages.cluster.editPushDesc.length).toBeGreaterThan(0);
    expect(messages.cluster.nameRequired.length).toBeGreaterThan(0);
  }
});
