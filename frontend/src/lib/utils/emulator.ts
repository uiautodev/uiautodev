import type { EmulatorCreatePlatform } from "$lib/api/schemas";

export const MAX_EMULATOR_NAME_LENGTH = 64;

export const EMULATOR_NAME_ERROR_KEYS = [
  "emulators.create.nameRequired",
  "emulators.create.nameInvalid",
  "emulators.create.nameTooLong",
  "emulators.create.nameTaken",
] as const;
export type EmulatorNameErrorKey = (typeof EMULATOR_NAME_ERROR_KEYS)[number];

/**
 * Live validation for the create-emulator dialog. The rules mirror the server:
 * Android AVD names only accept letters, numbers, '.', '_' and '-', while iOS
 * simulator names additionally allow inner spaces. Both must start with a
 * letter or number. Returns an i18n key, or null when the name is fine.
 */
export function validateEmulatorName(
  platform: EmulatorCreatePlatform,
  rawName: string,
  existingNames: string[],
): EmulatorNameErrorKey | null {
  const name = rawName.trim();
  if (!name) return "emulators.create.nameRequired";
  if (name.length > MAX_EMULATOR_NAME_LENGTH) return "emulators.create.nameTooLong";
  const valid =
    platform === "ios"
      ? /^[A-Za-z0-9](?:[A-Za-z0-9 ._-]*[A-Za-z0-9._-])?$/.test(name)
      : /^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(name);
  if (!valid) return "emulators.create.nameInvalid";
  if (existingNames.some((existing) => existing.toLowerCase() === name.toLowerCase())) {
    return "emulators.create.nameTaken";
  }
  return null;
}
