// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

test("TokenSettings exposes user search, role editing, reset and copy", async () => {
  const source = await Bun.file(new URL("./TokenSettings.svelte", import.meta.url)).text();

  expect(source).toContain("listUsers(token)");
  expect(source).toContain("filteredUsers");
  expect(source).toContain("updateUserRole(token, entry.id, next)");
  expect(source).toContain("resetUserToken(token, entry.id)");
  expect(source).toContain("updateTokenRole(token, entry.id, next)");
  expect(source).toContain("resetToken(token, entry.id)");
  expect(source).toContain('bind:value={userQuery}');
  expect(source).toContain("{$t(\"token.reset\")}");
});

test("observer role and user token strings exist in every locale", async () => {
  const zh = await Bun.file(new URL("../../i18n/locales/zh-CN.json", import.meta.url)).json();
  const en = await Bun.file(new URL("../../i18n/locales/en.json", import.meta.url)).json();
  for (const messages of [zh, en]) {
    expect(messages.token.role.observer.length).toBeGreaterThan(0);
    expect(messages.token.roleHint.observer.length).toBeGreaterThan(0);
    expect(messages.token.usersTitle.length).toBeGreaterThan(0);
    expect(messages.token.searchUsers.length).toBeGreaterThan(0);
    expect(messages.token.reset.length).toBeGreaterThan(0);
    expect(messages.me.copyToken.length).toBeGreaterThan(0);
  }
});
