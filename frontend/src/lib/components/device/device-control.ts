import type { Occupancy } from "$lib/api/schemas";

/**
 * What the device list offers as its primary action.
 *
 * `control` means the caller can open the device and start controlling it.
 * `takeover` means another identity currently controls it and the caller is
 * allowed to preempt that session; `unavailable` means the device is busy and
 * the caller can only observe it.
 */
export type DeviceControlAction = "control" | "takeover" | "unavailable";

export function deviceControlAction(occupancy: Occupancy | undefined): DeviceControlAction {
  if (!occupancy?.in_use || occupancy.mine) return "control";
  return occupancy.can_takeover ? "takeover" : "unavailable";
}

/**
 * i18n key of the list button label. A busy device the caller cannot preempt
 * says "unavailable" instead of repeating the occupancy column's "in use";
 * the tooltip names the reason.
 */
export function deviceControlLabelKey(action: DeviceControlAction): string {
  switch (action) {
    case "takeover":
      return "presence.takeover";
    case "unavailable":
      return "presence.controlUnavailableLabel";
    default:
      return "home.control";
  }
}
