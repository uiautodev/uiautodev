// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

const dialogSource = await Bun.file(new URL("./AvatarDialog.svelte", import.meta.url)).text();
const userMenuSource = await Bun.file(new URL("./UserMenu.svelte", import.meta.url)).text();

test("UserMenu opens the avatar dialog for every identity", () => {
  expect(userMenuSource).toContain('import AvatarDialog from "$lib/components/AvatarDialog.svelte"');
  expect(userMenuSource).toContain('<AvatarDialog bind:open={avatarOpen} />');
  expect(userMenuSource).toContain("openAvatarDialog");
  expect(userMenuSource).toContain('$t("me.avatar.change")');
});

test("AvatarDialog saves and removes avatars through the identity store", () => {
  expect(dialogSource).toContain("await identityStore.uploadAvatar(file)");
  expect(dialogSource).toContain("await identityStore.removeAvatar()");
  expect(dialogSource).toContain("const file = new File([blob]");
  expect(dialogSource).toContain("disabled={busy || !source}");
  expect(dialogSource).toContain('role="alert"');
});

test("AvatarDialog has labels in both locales", async () => {
  for (const locale of ["en", "zh-CN"]) {
    const messages = await Bun.file(new URL(`../i18n/locales/${locale}.json`, import.meta.url)).json();
    expect(messages.me.avatar.change).toBeTruthy();
    expect(messages.me.avatar.title).toBeTruthy();
    expect(messages.me.avatar.choose).toBeTruthy();
    expect(messages.me.avatar.remove).toBeTruthy();
    expect(messages.me.avatar.saveFailed).toBeTruthy();
  }
});
