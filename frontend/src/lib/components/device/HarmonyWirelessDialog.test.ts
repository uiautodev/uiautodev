// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { afterAll, afterEach, expect, mock, test } from "bun:test";
import { plugin } from "bun";
import { existsSync, statSync } from "node:fs";
import path from "node:path";
import { compile, compileModule } from "svelte/compiler";
import { readable } from "svelte/store";
import { Window } from "happy-dom";

const frontendRoot = path.resolve(import.meta.dir, "../../../..");
const srcLibRoot = path.join(frontendRoot, "src/lib");
const apiPath = path.join(srcLibRoot, "api/api.ts");

function resolveLocal(base: string): string | null {
  const candidates = [base];
  if (base.endsWith(".js")) {
    const stem = base.slice(0, -3);
    candidates.push(`${stem}.ts`, `${stem}.svelte.ts`, `${stem}.svelte`);
  }
  candidates.push(`${base}.ts`, `${base}.js`, `${base}.svelte`, `${base}/index.ts`, `${base}/index.js`);
  for (const candidate of candidates) {
    if (existsSync(candidate) && statSync(candidate).isFile()) return candidate;
  }
  return null;
}

plugin({
  name: "harmony-wireless-svelte-test",
  setup(build) {
    build.onResolve({ filter: /^\$lib\// }, (args) => {
      const resolved = resolveLocal(path.join(srcLibRoot, args.path.slice("$lib/".length)));
      return resolved ? { path: resolved } : undefined;
    });
    build.onLoad({ filter: /\.svelte$/ }, async (args) => {
      const source = await Bun.file(args.path).text();
      const compiled = compile(source, { filename: args.path, generate: "client" });
      return { contents: compiled.js.code, loader: "js" };
    });
    build.onLoad({ filter: /\.svelte\.(ts|js)$/ }, async (args) => {
      const source = await Bun.file(args.path).text();
      const compiled = compileModule(source, { filename: args.path, generate: "client" });
      return { contents: compiled.js.code, loader: "js" };
    });
  },
});

const domWindow = new Window({ url: "http://localhost/" });
const savedGlobals = new Map<string, PropertyDescriptor | undefined>();
function installGlobal(key: string, value: unknown) {
  if (!savedGlobals.has(key)) {
    savedGlobals.set(key, Object.getOwnPropertyDescriptor(globalThis, key));
  }
  try {
    Object.defineProperty(globalThis, key, { value, writable: true, configurable: true });
  } catch {
    // Ignore non-configurable runtime globals.
  }
}
for (const key of Object.getOwnPropertyNames(domWindow)) {
  if (key in globalThis) continue;
  installGlobal(key, (domWindow as any)[key]);
}
installGlobal("window", domWindow);
installGlobal("document", domWindow.document);

afterAll(() => {
  for (const [key, descriptor] of savedGlobals) {
    if (descriptor) {
      Object.defineProperty(globalThis, key, descriptor);
    } else {
      delete (globalThis as any)[key];
    }
  }
});

const actualI18n = await import("svelte-i18n");
const translator = readable((key: string, options?: { values?: Record<string, unknown> }) => {
  const error = options?.values?.error;
  return error ? `${key}: ${error}` : key;
});
mock.module("svelte-i18n", () => ({
  ...actualI18n,
  t: translator,
}));

interface Target {
  address: string;
  connected: boolean;
}

const state: {
  targets: Target[];
  calls: string[];
  listError: unknown;
  connectError: unknown;
  disconnectError: unknown;
} = {
  targets: [],
  calls: [],
  listError: null,
  connectError: null,
  disconnectError: null,
};

const actualApi = await import(apiPath);
mock.module(apiPath, () => ({
  ...actualApi,
  listHarmonyWirelessTargets: async () => {
    state.calls.push("list");
    if (state.listError) throw state.listError;
    return state.targets.map((target) => ({ ...target }));
  },
  connectHarmonyWireless: async (address: string) => {
    state.calls.push(`connect:${address}`);
    if (state.connectError) throw state.connectError;
    if (!state.targets.some((target) => target.address === address)) {
      state.targets.push({ address, connected: true });
    }
    return { address, connected: true };
  },
  disconnectHarmonyWireless: async (address: string) => {
    state.calls.push(`disconnect:${address}`);
    if (state.disconnectError) throw state.disconnectError;
    state.targets = state.targets.filter((target) => target.address !== address);
  },
}));

const { mount, unmount, flushSync } = await import("svelte");
const { default: HarmonyWirelessDialog } = await import(
  path.resolve(import.meta.dir, "HarmonyWirelessDialog.svelte")
);

let mounted: Record<string, unknown> | undefined;

function renderDialog(props: Record<string, unknown> = {}) {
  document.body.innerHTML = '<div id="app"></div>';
  mounted = mount(HarmonyWirelessDialog, {
    target: document.getElementById("app")!,
    props: { open: true, ...props },
  }) as Record<string, unknown>;
  flushSync();
}

async function waitFor(condition: () => boolean, description: string) {
  const deadline = Date.now() + 2000;
  for (;;) {
    flushSync();
    if (condition()) return;
    if (Date.now() > deadline) throw new Error(`timed out waiting for ${description}`);
    await new Promise((resolve) => setTimeout(resolve, 5));
  }
}

function setInputValue(input: HTMLInputElement, value: string) {
  input.value = value;
  input.dispatchEvent(new domWindow.Event("input", { bubbles: true }));
  flushSync();
}

function findButtonByText(text: string): HTMLButtonElement {
  const button = Array.from(document.querySelectorAll("button")).find((candidate) =>
    candidate.textContent?.includes(text),
  );
  if (!button) throw new Error(`button not found: ${text}`);
  return button;
}

function findButtonByLabel(label: string): HTMLButtonElement {
  const button = document.querySelector(`button[aria-label="${label}"]`) as HTMLButtonElement | null;
  if (!button) throw new Error(`button not found: ${label}`);
  return button;
}

function findDisconnectButton(address: string): HTMLButtonElement {
  const addressNode = Array.from(document.querySelectorAll("p")).find(
    (candidate) => candidate.textContent?.trim() === address,
  );
  if (!addressNode) throw new Error(`target row not found: ${address}`);
  const row = addressNode.parentElement?.parentElement;
  const button = row?.querySelector("button");
  if (!button) throw new Error(`disconnect button not found for ${address}`);
  return button;
}

afterEach(() => {
  if (mounted) unmount(mounted);
  mounted = undefined;
  document.body.innerHTML = "";
  state.targets = [];
  state.calls = [];
  state.listError = null;
  state.connectError = null;
  state.disconnectError = null;
});

test("opens the dialog, loads saved targets and refreshes on demand", async () => {
  state.targets = [
    { address: "192.168.1.100:5555", connected: true },
    { address: "192.168.1.200:5555", connected: false },
  ];
  renderDialog();

  await waitFor(
    () => state.calls.filter((call) => call === "list").length === 1 && document.body.textContent?.includes("192.168.1.100:5555"),
    "initial target list",
  );
  const content = document.body.textContent ?? "";
  expect(content).toContain("192.168.1.200:5555");
  expect(content).toContain("home.harmonyWireless.connected");
  expect(content).toContain("home.harmonyWireless.disconnected");

  findButtonByLabel("common.refresh").click();
  await waitFor(
    () => state.calls.filter((call) => call === "list").length === 2,
    "refresh to reload targets",
  );
});

test("connects a new address, reloads the list and removes a saved target", async () => {
  state.targets = [{ address: "192.168.1.100:5555", connected: true }];
  let changed = 0;
  renderDialog({ onchanged: () => (changed += 1) });

  await waitFor(
    () => state.calls.includes("list") && document.body.textContent?.includes("192.168.1.100:5555"),
    "initial target list",
  );

  const input = document.querySelector("input") as HTMLInputElement;
  setInputValue(input, "192.168.1.200:8710");
  const connectButton = findButtonByText("home.harmonyWireless.connect");
  expect(connectButton.disabled).toBe(false);
  connectButton.click();

  await waitFor(
    () => state.calls.includes("connect:192.168.1.200:8710") && state.calls.filter((call) => call === "list").length === 2,
    "connect and reload",
  );
  expect(state.calls).toEqual([
    "list",
    "connect:192.168.1.200:8710",
    "list",
  ]);
  expect(changed).toBe(1);
  await waitFor(() => document.body.textContent?.includes("192.168.1.200:8710"), "new target row");
  expect(input.value).toBe("");

  findDisconnectButton("192.168.1.200:8710").click();
  await waitFor(
    () => state.calls.includes("disconnect:192.168.1.200:8710") && state.calls.filter((call) => call === "list").length === 3,
    "disconnect and reload",
  );
  expect(state.calls).toEqual([
    "list",
    "connect:192.168.1.200:8710",
    "list",
    "disconnect:192.168.1.200:8710",
    "list",
  ]);
  expect(changed).toBe(2);
  await waitFor(() => !document.body.textContent?.includes("192.168.1.200:8710"), "removed target row");
});

test("shows load and connect errors returned by the API", async () => {
  state.listError = { response: { data: { message: "hdc missing" } } };
  renderDialog();

  await waitFor(
    () => document.querySelector('[role="alert"]')?.textContent?.includes("home.harmonyWireless.loadFailed") ?? false,
    "load error alert",
  );
  expect(document.querySelector('[role="alert"]')?.textContent).toContain("hdc missing");

  state.listError = null;
  state.connectError = { response: { data: { message: "port unreachable" } } };
  findButtonByLabel("common.refresh").click();
  await waitFor(
    () => document.querySelector('[role="alert"]') === null,
    "load error to clear on refresh",
  );

  const input = document.querySelector("input") as HTMLInputElement;
  setInputValue(input, "192.168.1.300:8710");
  findButtonByText("home.harmonyWireless.connect").click();
  await waitFor(
    () => document.querySelector('[role="alert"]')?.textContent?.includes("home.harmonyWireless.connectFailed") ?? false,
    "connect error alert",
  );
  expect(document.querySelector('[role="alert"]')?.textContent).toContain("port unreachable");
  expect(state.calls).toContain("connect:192.168.1.300:8710");
  expect(input.value).toBe("192.168.1.300:8710");
});

test("home page shows the wireless entry only on the harmony tab", async () => {
  const home = await Bun.file(new URL("../../../routes/+page.svelte", import.meta.url)).text();
  expect(home).toContain('{#if platformFilter === "harmony"}');
  expect(home).toContain("HarmonyWirelessDialog");
  expect(home).toContain("harmonyWirelessOpen");
});

test("harmony wireless labels exist in both locales", async () => {
  const zh = await Bun.file(new URL("../../i18n/locales/zh-CN.json", import.meta.url)).json();
  const en = await Bun.file(new URL("../../i18n/locales/en.json", import.meta.url)).json();
  const keys = [
    "button",
    "title",
    "description",
    "addressPlaceholder",
    "connect",
    "connecting",
    "connectFailed",
    "saved",
    "empty",
    "connected",
    "disconnected",
    "disconnect",
    "disconnecting",
    "disconnectFailed",
    "loadFailed",
  ];
  for (const key of keys) {
    expect(zh.home.harmonyWireless[key]).toBeTruthy();
    expect(en.home.harmonyWireless[key]).toBeTruthy();
  }
});
