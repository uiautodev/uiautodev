// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

const source = await Bun.file(new URL("./PresenceBadge.svelte", import.meta.url)).text();

test("the applicant can see shared-link viewers on the device page", () => {
  expect(source).toContain("occupancy?.shared_viewers");
  expect(source).toContain("presence.sharedViewers");
  // Viewers are not device sessions, so they use their own icon and stack.
  expect(source).toContain("Users");
  expect(source).toContain("AvatarStack occupants={sharedViewers}");
});

test("a viewer does not see its own shared-viewer list", () => {
  expect(source).toContain('occupancy?.shared === true ? [] : (occupancy?.shared_viewers ?? [])');
});
