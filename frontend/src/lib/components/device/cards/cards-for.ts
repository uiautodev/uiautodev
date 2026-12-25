// Card keys shown in the device page's common tab. Kept as plain data so the
// selection logic can be unit tested without mounting Svelte components.
export const DEVICE_CARD_KEYS = [
  "deviceConnect",
  "appInstall",
  "currentApp",
  "clipboard",
  "language",
  "location",
] as const;

export type DeviceCardKey = (typeof DEVICE_CARD_KEYS)[number];

/**
 * Only the cards that make sense for the platform are shown: iOS exposes a
 * WDA/devicekit endpoint and app install goes through WDA, but it has no
 * clipboard API; location is available on all iOS devices, Android emulators
 * and MYT cloud phones. The demo device has no app management at all.
 */
export function cardsFor(platform: string, locationSupported: boolean, languageSupported: boolean): DeviceCardKey[] {
  if (platform === "ios") {
    const cards: DeviceCardKey[] = ["deviceConnect", "appInstall"];
    if (languageSupported) cards.push("language");
    if (locationSupported) cards.push("location");
    return cards;
  }
  if (platform === "demo") return [];
  const cards: DeviceCardKey[] = ["appInstall", "currentApp", "clipboard"];
  // Only Android (including legacy MYT devices) exposes an adb forwarding
  // endpoint through /connect.
  if (platform === "android" || platform === "myt") cards.unshift("deviceConnect");
  if (languageSupported) cards.push("language");
  if (locationSupported) cards.push("location");
  return cards;
}
