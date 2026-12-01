/**
 * Failure causes the server reports as stable close-reason tokens instead of a
 * free-form message, so the UI can translate them. Keep in sync with the
 * closeReason* constants in webserver/device/androidscrcpy.go.
 */
export const ScrcpyCloseReason = {
  DeviceOffline: "device_offline",
  DeviceUnauthorized: "device_unauthorized",
  DeviceMissing: "device_missing",
} as const;

export type ScrcpyCloseReason = (typeof ScrcpyCloseReason)[keyof typeof ScrcpyCloseReason];

const closeReasonKeys: Record<string, string> = {
  [ScrcpyCloseReason.DeviceOffline]: "screen.status.closeReason.deviceOffline",
  [ScrcpyCloseReason.DeviceUnauthorized]: "screen.status.closeReason.deviceUnauthorized",
  [ScrcpyCloseReason.DeviceMissing]: "screen.status.closeReason.deviceMissing",
};

/**
 * i18n key for a close reason token, or undefined when the server sent a
 * free-form message that has to be shown as it is.
 */
export function closeReasonI18nKey(reason: string): string | undefined {
  return closeReasonKeys[reason];
}
