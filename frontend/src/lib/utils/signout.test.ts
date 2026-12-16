// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import { DEFAULT_SIGNOUT_URL, resolveSignoutURL } from "./signout";

test("empty signout urls fall back to the oauth2-proxy default", () => {
  expect(resolveSignoutURL("")).toBe(DEFAULT_SIGNOUT_URL);
  expect(resolveSignoutURL("   ")).toBe(DEFAULT_SIGNOUT_URL);
  expect(resolveSignoutURL(undefined)).toBe(DEFAULT_SIGNOUT_URL);
  expect(resolveSignoutURL(null)).toBe(DEFAULT_SIGNOUT_URL);
});

test("configured signout urls are kept", () => {
  expect(resolveSignoutURL("/custom/signout")).toBe("/custom/signout");
  expect(resolveSignoutURL(" https://sso.example.com/logout ")).toBe("https://sso.example.com/logout");
});
