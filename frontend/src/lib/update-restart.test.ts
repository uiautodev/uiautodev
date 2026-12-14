// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import { serverRestartFinished } from "./update-restart";

function versionCheck(current: string, latest: string) {
  return {
    current_version: current,
    latest_version: latest,
    update_available: current !== latest,
  };
}

test("the restart finishes once the server runs the release", () => {
  expect(serverRestartFinished(versionCheck("1.2.4", "1.2.4"), "1.2.3")).toBe(true);
});

test("a restarted server without an update finishes the restart", () => {
  // The release check can lag behind a dev build; running the latest release
  // is still a finished upgrade.
  expect(serverRestartFinished(versionCheck("1.2.4", "1.2.4"), "dev-abc123")).toBe(true);
});

test("a changed version finishes the restart", () => {
  expect(
    serverRestartFinished({ current_version: "1.2.4", latest_version: "1.2.5", update_available: true }, "1.2.3"),
  ).toBe(true);
});

test("the old version still reporting an update keeps waiting", () => {
  expect(serverRestartFinished(versionCheck("1.2.3", "1.2.4"), "1.2.3")).toBe(false);
});

test("an empty version never counts as a finished restart", () => {
  expect(serverRestartFinished(versionCheck("", "1.2.4"), "1.2.3")).toBe(false);
});

test("without the previous version only an up-to-date server finishes the restart", () => {
  // The old process may still answer; a still-available update must keep the
  // wait going even though there is no version change to compare.
  expect(serverRestartFinished(versionCheck("1.2.4", "1.2.5"), "")).toBe(false);
  expect(serverRestartFinished(versionCheck("1.2.4", "1.2.4"), "")).toBe(true);
});
