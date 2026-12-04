export type CopyStatus = "success" | "failure";

const DIALOG_SELECTOR = '[role="dialog"], [role="alertdialog"]';

/**
 * Copies text with the async Clipboard API when the page is a secure context,
 * and falls back to execCommand otherwise (plain HTTP on a LAN address and some
 * desktop webviews do not expose `navigator.clipboard`).
 */
export async function copyText(text: string): Promise<CopyStatus> {
  if (navigator.clipboard && window.isSecureContext) {
    try {
      await navigator.clipboard.writeText(text);
      return "success";
    } catch {
      // The webview may expose the API but reject the write (for example when
      // the clipboard permission is missing); fall through instead of
      // reporting a failure while execCommand can still copy.
    }
  }
  return execCommandCopy(text);
}

/** Returns the modal dialog that is trapping focus, if any is open. */
function focusContainer(): Element {
  // The clicked button is inside the dialog, so it is the closest one to the
  // copy control. Safari does not focus buttons on click, so fall back to the
  // last open dialog in the document (the topmost of nested dialogs).
  const fromFocus = document.activeElement?.closest?.(DIALOG_SELECTOR);
  if (fromFocus) return fromFocus;
  const dialogs = document.querySelectorAll(DIALOG_SELECTOR);
  return dialogs.length > 0 ? dialogs[dialogs.length - 1] : document.body;
}

/**
 * Copies text through a temporary textarea.
 *
 * The textarea must be mounted inside the active dialog: modal focus traps pull
 * focus back to the dialog when a body-level node steals it, and execCommand
 * then copies the previous selection while still returning true. That is how
 * the node-token dialog ended up showing a success icon with an empty clipboard.
 */
export function execCommandCopy(text: string): CopyStatus {
  if (typeof document.execCommand !== "function") return "failure";
  const previousFocus = document.activeElement;
  let textarea: HTMLTextAreaElement | undefined;

  try {
    textarea = document.createElement("textarea");
    textarea.value = text;
    textarea.setAttribute("readonly", "");
    textarea.style.position = "fixed";
    textarea.style.top = "0";
    textarea.style.left = "0";
    textarea.style.opacity = "0";
    focusContainer().appendChild(textarea);
    textarea.focus();
    textarea.select();
    textarea.setSelectionRange(0, text.length);

    // Without focus the command copies whatever was selected before, so only
    // report success when the textarea actually received focus.
    return document.activeElement === textarea && document.execCommand("copy") ? "success" : "failure";
  } catch {
    // Keep the contract that copyText resolves with a status instead of
    // rejecting: the button has no catch and would stay in a half-copied state.
    return "failure";
  } finally {
    textarea?.remove();
    try {
      (previousFocus as HTMLElement | null)?.focus?.();
    } catch {
      // Restoring focus is best effort; the copy status is already decided.
    }
  }
}
