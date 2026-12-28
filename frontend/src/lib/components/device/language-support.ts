export interface DeviceLanguageOption {
  code: string;
  labelKey: string;
}

/** Common system languages shown in the device language picker. */
export const DEVICE_LANGUAGES: readonly DeviceLanguageOption[] = [
  { code: "zh-CN", labelKey: "device.language.options.zhCN" },
  { code: "zh-TW", labelKey: "device.language.options.zhTW" },
  { code: "zh-HK", labelKey: "device.language.options.zhHK" },
  { code: "en-US", labelKey: "device.language.options.enUS" },
  { code: "en-GB", labelKey: "device.language.options.enGB" },
  { code: "ja-JP", labelKey: "device.language.options.ja" },
  { code: "ko-KR", labelKey: "device.language.options.ko" },
  { code: "fr-FR", labelKey: "device.language.options.frFR" },
  { code: "fr-CA", labelKey: "device.language.options.frCA" },
  { code: "de-DE", labelKey: "device.language.options.de" },
  { code: "es-ES", labelKey: "device.language.options.esES" },
  { code: "es-MX", labelKey: "device.language.options.esMX" },
  { code: "pt-BR", labelKey: "device.language.options.ptBR" },
  { code: "pt-PT", labelKey: "device.language.options.ptPT" },
  { code: "ru-RU", labelKey: "device.language.options.ru" },
  { code: "it-IT", labelKey: "device.language.options.it" },
  { code: "nl-NL", labelKey: "device.language.options.nl" },
  { code: "pl-PL", labelKey: "device.language.options.pl" },
  { code: "tr-TR", labelKey: "device.language.options.tr" },
  { code: "ar-SA", labelKey: "device.language.options.ar" },
  { code: "hi-IN", labelKey: "device.language.options.hi" },
  { code: "th-TH", labelKey: "device.language.options.th" },
  { code: "vi-VN", labelKey: "device.language.options.vi" },
  { code: "id-ID", labelKey: "device.language.options.id" },
  { code: "ms-MY", labelKey: "device.language.options.ms" },
  { code: "sv-SE", labelKey: "device.language.options.sv" },
  { code: "da-DK", labelKey: "device.language.options.da" },
  { code: "nb-NO", labelKey: "device.language.options.nb" },
  { code: "fi-FI", labelKey: "device.language.options.fi" },
  { code: "cs-CZ", labelKey: "device.language.options.cs" },
  { code: "el-GR", labelKey: "device.language.options.el" },
  { code: "he-IL", labelKey: "device.language.options.he" },
  { code: "uk-UA", labelKey: "device.language.options.uk" },
];

/**
 * Whether the device supports reading and setting its system language.
 *
 * The backend supports Android emulators, Huawei CPH cloudphones and iOS
 * simulators only; physical devices, vphone, MYT, HarmonyOS and the demo device
 * return unsupported.
 */
export function supportsDeviceLanguage(
  platform: string,
  deviceId: string,
  props?: Record<string, any>,
  deviceType?: string,
): boolean {
  if (deviceType === "myt" || platform === "myt") return false;
  if (platform === "ios") return deviceType === "simulator" || props?.simulator === true;
  if (platform !== "android") return false;
  // Huawei CPH cloudphones switch languages with `am update-config --locale`.
  if (deviceType === "cloudphone") return true;
  if (deviceType === "emulator" || props?.emulator === true) return true;
  const serial = typeof props?.serial === "string" ? props.serial : "";
  return serial.startsWith("emulator-") || deviceId.includes("emulator-");
}
