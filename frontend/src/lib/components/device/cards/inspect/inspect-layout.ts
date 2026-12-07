export const INSPECT_LAYOUTS = ["horizontal", "vertical"] as const;

export type InspectLayout = (typeof INSPECT_LAYOUTS)[number];

// The persisted value is user-editable, so anything outside the enum falls back
// to the default side-by-side split instead of reaching the pane group.
export function normalizeInspectLayout(value: unknown): InspectLayout {
  return INSPECT_LAYOUTS.find((layout) => layout === value) ?? "horizontal";
}

export function nextInspectLayout(current: unknown): InspectLayout {
  return normalizeInspectLayout(current) === "horizontal" ? "vertical" : "horizontal";
}
