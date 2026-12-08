const LINE_HEIGHT_PX = 40;
const DOM_DELTA_LINE = 1;
const DOM_DELTA_PAGE = 2;

function deltaToPixels(event: WheelEvent, pageWidth: number): number {
  switch (event.deltaMode) {
    case DOM_DELTA_LINE:
      return event.deltaY * LINE_HEIGHT_PX;
    case DOM_DELTA_PAGE:
      return event.deltaY * pageWidth;
    default:
      return event.deltaY;
  }
}

/**
 * Pans a horizontally overflowing tab strip with a vertical mouse wheel so
 * tabs beyond the visible width stay reachable without a trackpad.
 */
export function scrollTabsOnWheel(event: WheelEvent) {
  const list = event.currentTarget as HTMLElement | null;
  if (!list || event.deltaY === 0) return;

  const max = list.scrollWidth - list.clientWidth;
  // Rounding can report a 1px overflow for sub-pixel layouts; treating that as
  // scrollable would swallow the page wheel over a strip that is not scrolling.
  if (max <= 1) return;

  const next = Math.min(max, Math.max(0, list.scrollLeft + deltaToPixels(event, list.clientWidth)));
  if (next === list.scrollLeft) return;

  list.scrollLeft = next;
  event.preventDefault();
}
