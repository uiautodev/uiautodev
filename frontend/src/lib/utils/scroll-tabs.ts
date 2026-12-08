/**
 * Pans a horizontally overflowing tab strip with a vertical mouse wheel so
 * tabs beyond the visible width stay reachable without a trackpad.
 */
export function scrollTabsOnWheel(event: WheelEvent) {
  const list = event.currentTarget as HTMLElement | null;
  if (!list || event.deltaY === 0 || list.scrollWidth <= list.clientWidth) return;
  list.scrollLeft += event.deltaY;
  event.preventDefault();
}
