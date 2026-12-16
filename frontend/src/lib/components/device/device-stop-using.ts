import type { Occupancy } from "$lib/api/schemas";

/**
 * Whether the current identity holds a control session on the device, so the
 * device page can offer a manual stop action.
 */
export function canStopUsing(occupancy: Occupancy | null | undefined): boolean {
  return occupancy?.mine === true && (occupancy.state === "mine" || occupancy.state === "shared");
}
