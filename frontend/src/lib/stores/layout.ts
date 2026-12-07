export const LAYOUTS = ["horizontal", "vertical"] as const;

export type LayoutDirection = (typeof LAYOUTS)[number];

// localStorage is user-editable, so anything outside the enum falls back to the
// default side-by-side layout instead of reaching a pane group.
export function normalizeLayoutDirection(value: unknown): LayoutDirection {
  return LAYOUTS.find((layout) => layout === value) ?? "horizontal";
}

export function nextLayoutDirection(current: unknown): LayoutDirection {
  return normalizeLayoutDirection(current) === "horizontal" ? "vertical" : "horizontal";
}

export function readLayoutDirection(key: string): LayoutDirection {
  if (typeof window === "undefined") return "horizontal";
  try {
    return normalizeLayoutDirection(window.localStorage.getItem(key));
  } catch {
    return "horizontal";
  }
}

export function writeLayoutDirection(key: string, value: LayoutDirection) {
  if (typeof window === "undefined") return;
  try {
    window.localStorage.setItem(key, value);
  } catch {
    // Ignore storage write failures (quota / private mode / disabled storage).
  }
}
