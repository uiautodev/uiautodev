// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { describe, expect, test } from "bun:test";
import type { ClusterSlave } from "$lib/api/schemas.js";
import { buildClusterEditUpdates, canSaveClusterEdit, type ClusterEditState } from "./cluster-edit.js";

const slave = (overrides: Partial<ClusterSlave> = {}): ClusterSlave => ({
  id: "s1",
  name: "Office",
  mode: "push",
  has_token: false,
  online: false,
  disabled: false,
  include_nested: false,
  last_seen: "",
  device_count: 0,
  created_at: "",
  ...overrides,
});

const state = (overrides: Partial<ClusterEditState> = {}): ClusterEditState => ({
  name: "Office",
  url: "",
  useBasicAuth: false,
  token: "",
  username: "",
  password: "",
  insecureTls: false,
  ...overrides,
});

describe("buildClusterEditUpdates", () => {
  test("push nodes only submit the trimmed name", () => {
    const result = buildClusterEditUpdates(slave(), state({ name: "  Beijing  " }), []);
    expect(result).toEqual({ ok: true, updates: { name: "Beijing" } });
    if (result.ok) expect("direct" in result.updates).toBe(false);
  });

  test("empty and duplicate names are rejected", () => {
    expect(buildClusterEditUpdates(slave(), state({ name: "   " }), [])).toEqual({
      ok: false,
      errorKey: "cluster.nameRequired",
    });
    expect(
      buildClusterEditUpdates(slave(), state({ name: "oFFice" }), [slave({ id: "s0", name: "office" }), slave()]),
    ).toEqual({
      ok: false,
      errorKey: "cluster.duplicateName",
    });
  });

  test("direct nodes keep an existing token when the token field is empty", () => {
    const direct = slave({ mode: "direct", has_token: true, url: "https://old.example:33299" });
    const result = buildClusterEditUpdates(
      direct,
      state({ name: "Lab", url: " https://new.example:33299 ", insecureTls: true }),
      [direct],
    );
    expect(result).toEqual({
      ok: true,
      updates: {
        name: "Lab",
        direct: { url: "https://new.example:33299", insecure_tls: true },
      },
    });
  });

  test("direct nodes switch between API token and Basic Auth", () => {
    const direct = slave({ mode: "direct", has_token: false, url: "https://old.example:33299" });
    expect(
      buildClusterEditUpdates(
        direct,
        state({ url: "https://old.example:33299", token: " ua-new ", username: "old", password: "old" }),
        [],
      ),
    ).toEqual({
      ok: true,
      updates: {
        name: "Office",
        direct: {
          url: "https://old.example:33299",
          insecure_tls: false,
          token: "ua-new",
          username: "",
          password: "",
        },
      },
    });
    expect(
      buildClusterEditUpdates(
        slave({ mode: "direct", has_token: true, url: "https://old.example:33299" }),
        state({
          url: "https://old.example:33299",
          useBasicAuth: true,
          username: " admin ",
          password: "secret",
        }),
        [],
      ),
    ).toEqual({
      ok: true,
      updates: {
        name: "Office",
        direct: {
          url: "https://old.example:33299",
          insecure_tls: false,
          token: "",
          username: "admin",
          password: "secret",
        },
      },
    });
  });

  test("direct nodes validate required fields", () => {
    const direct = slave({ mode: "direct", has_token: true, url: "https://old.example:33299" });
    expect(buildClusterEditUpdates(direct, state({ url: " " }), [])).toEqual({
      ok: false,
      errorKey: "cluster.directFieldsRequired",
    });
    expect(
      buildClusterEditUpdates(
        slave({ mode: "direct", has_token: true, url: "https://old.example:33299" }),
        state({ url: "https://old.example:33299", useBasicAuth: true, username: "admin" }),
        [],
      ),
    ).toEqual({
      ok: false,
      errorKey: "cluster.apiTokenRequired",
    });
  });
});

describe("canSaveClusterEdit", () => {
  test("requires a name and valid direct credentials", () => {
    expect(canSaveClusterEdit(null, state())).toBe(false);
    expect(canSaveClusterEdit(slave(), state({ name: "  " }))).toBe(false);
    expect(canSaveClusterEdit(slave(), state({ name: "Lab" }))).toBe(true);
    expect(canSaveClusterEdit(slave(), state({ name: "office" }), [slave({ id: "s0", name: "Office" })])).toBe(false);
    expect(canSaveClusterEdit(slave({ mode: "direct" }), state({ url: "" }))).toBe(false);
    expect(canSaveClusterEdit(slave({ mode: "direct", has_token: true }), state({ url: "https://x" }))).toBe(true);
  });
});

test("cluster edit strings exist in every locale", async () => {
  const zh = await Bun.file(new URL("../../i18n/locales/zh-CN.json", import.meta.url)).json();
  const en = await Bun.file(new URL("../../i18n/locales/en.json", import.meta.url)).json();
  for (const messages of [zh, en]) {
    expect(messages.cluster.editTitle.length).toBeGreaterThan(0);
    expect(messages.cluster.editDirectDesc.length).toBeGreaterThan(0);
    expect(messages.cluster.editPushDesc.length).toBeGreaterThan(0);
    expect(messages.cluster.nameRequired.length).toBeGreaterThan(0);
    expect(messages.cluster.upgrade.length).toBeGreaterThan(0);
    expect(messages.cluster.upgradeConfirm.length).toBeGreaterThan(0);
    expect(messages.cluster.upgradeRequested.length).toBeGreaterThan(0);
    expect(messages.cluster.upgradeFailed.length).toBeGreaterThan(0);
    expect(messages.cluster.neverOnline.length).toBeGreaterThan(0);
    expect(messages.cluster.lastSeenJustNow.length).toBeGreaterThan(0);
    expect(messages.cluster.lastSeenMinutes.length).toBeGreaterThan(0);
    expect(messages.cluster.lastSeenHours.length).toBeGreaterThan(0);
    expect(messages.cluster.lastSeenDays.length).toBeGreaterThan(0);
    expect(messages.cluster.lastSeenMonths.length).toBeGreaterThan(0);
    expect(messages.cluster.lastSeenYears.length).toBeGreaterThan(0);
  }
});

test("cluster settings show node IP, relative last seen and upgrade action", async () => {
  const source = await Bun.file(new URL("./ClusterSettings.svelte", import.meta.url)).text();
  expect(source).toContain('$t("cluster.ipLabel")');
  expect(source).toContain("relativeLastSeen(slave.last_seen)");
  expect(source).toContain("notice = $t(\"cluster.upgradeRequested\"");
  expect(source).toContain("upgradeClusterSlave(token, slave.id)");
  expect(source).toContain('$t("cluster.upgrade")');
});
