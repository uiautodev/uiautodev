// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { afterEach, expect, test } from "bun:test";
import { copyText } from "./clipboard";

// A tiny DOM shim instead of a dependency: the behaviour under test is focus,
// and jsdom/happy-dom do not reproduce the modal focus trap that caused the bug.
class FakeElement {
  tagName: string;
  role = "";
  value = "";
  style: Record<string, string> = {};
  parentNode: FakeElement | null = null;
  children: FakeElement[] = [];
  selectionStart = 0;
  selectionEnd = 0;

  constructor(tagName: string) {
    this.tagName = tagName.toUpperCase();
  }

  appendChild(child: FakeElement) {
    child.parentNode = this;
    this.children.push(child);
    return child;
  }

  remove() {
    if (!this.parentNode) return;
    this.parentNode.children = this.parentNode.children.filter((child) => child !== this);
    this.parentNode = null;
  }

  setAttribute(name: string, value: string) {
    if (name === "role") this.role = value;
  }

  matchesDialog() {
    return this.role === "dialog" || this.role === "alertdialog";
  }

  closest(selector: string) {
    if (!selector.includes("alertdialog")) return null;
    let node: FakeElement | null = this;
    while (node) {
      if (node.matchesDialog()) return node;
      node = node.parentNode;
    }
    return null;
  }

  focus() {
    focusElement(this);
  }

  select() {}

  setSelectionRange(start: number, end: number) {
    this.selectionStart = start;
    this.selectionEnd = end;
  }
}

const originals = {
  document: Object.getOwnPropertyDescriptor(globalThis, "document"),
  navigator: Object.getOwnPropertyDescriptor(globalThis, "navigator"),
  window: Object.getOwnPropertyDescriptor(globalThis, "window"),
};

let body: FakeElement;
let dialog: FakeElement | null;
let focusTrap: FakeElement | null;
let activeElement: FakeElement;
let copied = "";
let copiedFromDialog = false;
let clipboardWrite: ((text: string) => Promise<void>) | undefined;

function isInside(node: FakeElement, ancestor: FakeElement): boolean {
  let current: FakeElement | null = node;
  while (current) {
    if (current === ancestor) return true;
    current = current.parentNode;
  }
  return false;
}

function collectDialogs(node: FakeElement, found: FakeElement[]) {
  for (const child of node.children) {
    if (child.matchesDialog()) found.push(child);
    collectDialogs(child, found);
  }
}

// Bits-ui's AlertDialog traps focus: anything focused outside the dialog is
// pulled back to the dialog root. This is what made execCommand copy an empty
// selection even though the temporary textarea had selected the token. The
// trap does not need a dialog role: any focus scope behaves the same way.
function focusElement(element: FakeElement) {
  if (focusTrap && !isInside(element, focusTrap)) {
    activeElement = focusTrap;
    return;
  }
  activeElement = element;
}

type DOMParts = {
  withDialog: boolean;
  focusButton: boolean;
  /** Trap focus in a container without a dialog role (a custom focus scope). */
  trapWithoutRole?: boolean;
  /** Make execCommand throw to exercise the error path. */
  execThrows?: boolean;
};

function installDOM({ withDialog, focusButton, trapWithoutRole = false, execThrows = false }: DOMParts) {
  body = new FakeElement("body");
  dialog = null;
  focusTrap = null;
  if (trapWithoutRole) {
    focusTrap = new FakeElement("div");
    body.appendChild(focusTrap);
    activeElement = focusTrap;
  } else if (withDialog) {
    dialog = new FakeElement("div");
    dialog.setAttribute("role", "alertdialog");
    body.appendChild(dialog);
    const copyButton = new FakeElement("button");
    dialog.appendChild(copyButton);
    focusTrap = dialog;
    // Safari does not focus buttons on click; the dialog itself keeps focus.
    activeElement = focusButton ? copyButton : dialog;
  } else {
    activeElement = body;
  }
  copied = "";
  copiedFromDialog = false;
  const document = {
    body,
    get activeElement() {
      return activeElement;
    },
    createElement: (tag: string) => new FakeElement(tag),
    querySelectorAll: (selector: string) => {
      const found: FakeElement[] = [];
      if (selector.includes("alertdialog")) collectDialogs(body, found);
      return found;
    },
    execCommand: (command: string) => {
      if (command !== "copy") return false;
      if (execThrows) throw new Error("execCommand is not allowed");
      // Chromium reports success even when focus escaped the textarea and the
      // previous (empty) selection is copied.
      if (activeElement.tagName === "TEXTAREA") {
        copied = activeElement.value;
        copiedFromDialog = Boolean(dialog && isInside(activeElement, dialog));
      }
      return true;
    },
  };
  Object.defineProperty(globalThis, "document", { value: document, configurable: true });
  Object.defineProperty(globalThis, "navigator", {
    value: clipboardWrite ? { clipboard: { writeText: clipboardWrite } } : {},
    configurable: true,
  });
  Object.defineProperty(globalThis, "window", {
    value: { isSecureContext: Boolean(clipboardWrite) },
    configurable: true,
  });
}

afterEach(() => {
  for (const [name, descriptor] of Object.entries(originals)) {
    if (descriptor) Object.defineProperty(globalThis, name, descriptor);
  }
  clipboardWrite = undefined;
});

test("uses the async clipboard API in a secure context", async () => {
  let written = "";
  clipboardWrite = async (text) => {
    written = text;
  };
  installDOM({ withDialog: false, focusButton: false });

  await expect(copyText("token-123")).resolves.toBe("success");
  expect(written).toBe("token-123");
});

test("falls back when a secure-context webview rejects the clipboard write", async () => {
  clipboardWrite = async () => {
    throw new Error("clipboard permission denied");
  };
  installDOM({ withDialog: false, focusButton: false });

  await expect(copyText("token-123")).resolves.toBe("success");
  expect(copied).toBe("token-123");
});

test("copies from inside the dialog that traps focus", async () => {
  installDOM({ withDialog: true, focusButton: true });

  await expect(copyText("u-abcd-secret")).resolves.toBe("success");
  expect(copied).toBe("u-abcd-secret");
  expect(copiedFromDialog).toBe(true);
  expect(dialog?.children.some((child) => child.tagName === "TEXTAREA")).toBe(false);
  expect(activeElement.tagName).toBe("BUTTON");
});

test("finds the dialog when the browser does not focus the clicked button", async () => {
  installDOM({ withDialog: true, focusButton: false });

  await expect(copyText("u-efgh-secret")).resolves.toBe("success");
  expect(copied).toBe("u-efgh-secret");
  expect(copiedFromDialog).toBe(true);
});

test("does not report success when another focus scope steals the textarea", async () => {
  installDOM({ withDialog: false, focusButton: false, trapWithoutRole: true });

  await expect(copyText("u-ijkl-secret")).resolves.toBe("failure");
  expect(copied).toBe("");
  expect(activeElement).toBe(focusTrap);
});

test("returns failure when execCommand throws and still removes the textarea", async () => {
  installDOM({ withDialog: false, focusButton: false, execThrows: true });

  await expect(copyText("u-mnop-secret")).resolves.toBe("failure");
  expect(copied).toBe("");
  expect(body.children.some((child) => child.tagName === "TEXTAREA")).toBe(false);
});
