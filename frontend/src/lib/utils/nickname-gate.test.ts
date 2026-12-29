// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import type { Me } from "$lib/api/schemas";
import { IDENTITY_WAIT_TIMEOUT_MS, nicknameRequired, waitForIdentity } from "./nickname-gate";

function me(overrides: Partial<Me> = {}): Me {
  return {
    id: "anon:1234abcd",
    name: "Anonymous",
    email: "",
    anonymous: true,
    auth_source: "anonymous",
    avatar_url: "",
    signout_url: "",
    presence_enabled: true,
    auth_required: false,
    ...overrides,
  };
}

test("an anonymous browser without a nickname is gated", () => {
  expect(nicknameRequired({ me: me(), desktop: false, embedMode: null, identityChecked: true })).toBe(true);
});

test("a chosen nickname or a non-anonymous identity removes the gate", () => {
  expect(nicknameRequired({ me: me({ nickname: "Alice" }), desktop: false, embedMode: null, identityChecked: true })).toBe(
    false,
  );
  expect(nicknameRequired({ me: me({ anonymous: false }), desktop: false, embedMode: null, identityChecked: true })).toBe(
    false,
  );
});

test("the gate stays open before /me settles and when /me failed", () => {
  expect(nicknameRequired({ me: me(), desktop: false, embedMode: null, identityChecked: false })).toBe(false);
  expect(nicknameRequired({ me: null, desktop: false, embedMode: null, identityChecked: true })).toBe(false);
});

test("desktop and require_identity never show the nickname gate", () => {
  expect(nicknameRequired({ me: me(), desktop: true, embedMode: null, identityChecked: true })).toBe(false);
  expect(nicknameRequired({ me: me({ auth_required: true }), desktop: false, embedMode: null, identityChecked: true })).toBe(
    false,
  );
});

test("shared session links skip the gate for anonymous viewers", () => {
  expect(nicknameRequired({ me: me(), desktop: false, embedMode: null, identityChecked: true, sharedSession: true })).toBe(
    false,
  );
  // Without the shared link the same identity is still gated.
  expect(nicknameRequired({ me: me(), desktop: false, embedMode: null, identityChecked: true, sharedSession: false })).toBe(
    true,
  );
});

test("read-only embeds skip the gate while control embeds still need a name", () => {
  expect(nicknameRequired({ me: me(), desktop: false, embedMode: "readonly", identityChecked: true })).toBe(false);
  expect(nicknameRequired({ me: me(), desktop: false, embedMode: "control", identityChecked: true })).toBe(true);
  expect(nicknameRequired({ me: me({ nickname: "Alice" }), desktop: false, embedMode: "control", identityChecked: true })).toBe(
    false,
  );
});

test("waitForIdentity gives up on a hung /me after the timeout", async () => {
  expect(IDENTITY_WAIT_TIMEOUT_MS).toBe(5000);
  const started = Date.now();
  await waitForIdentity(new Promise(() => {}), 10);
  expect(Date.now() - started).toBeGreaterThanOrEqual(5);
});

test("waitForIdentity releases the page when /me rejects", async () => {
  await waitForIdentity(Promise.reject(new Error("offline")), 5000);
});
