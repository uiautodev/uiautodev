// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { describe, expect, test } from "bun:test";
import { MAX_EMULATOR_NAME_LENGTH, validateEmulatorName } from "./emulator";

describe("validateEmulatorName", () => {
  test("Android AVD names follow the avdmanager rules", () => {
    expect(validateEmulatorName("android", "Pixel_9_API_34", [])).toBeNull();
    expect(validateEmulatorName("android", "api-34.test", [])).toBeNull();
    expect(validateEmulatorName("android", "with space", [])).toBe("emulators.create.nameInvalid");
    expect(validateEmulatorName("android", "中文", [])).toBe("emulators.create.nameInvalid");
    expect(validateEmulatorName("android", "-leading", [])).toBe("emulators.create.nameInvalid");
    expect(validateEmulatorName("android", "", [])).toBe("emulators.create.nameRequired");
  });

  test("iOS simulator names allow inner spaces", () => {
    expect(validateEmulatorName("ios", "iPhone 16 Pro", [])).toBeNull();
    expect(validateEmulatorName("ios", " padded ", [])).toBeNull();
    expect(validateEmulatorName("ios", "with/slash", [])).toBe("emulators.create.nameInvalid");
  });

  test("names are unique across the platform list", () => {
    const existing = ["iPhone 16 Pro"];
    expect(validateEmulatorName("ios", "iPhone 16 Pro", existing)).toBe("emulators.create.nameTaken");
    expect(validateEmulatorName("ios", "iphone 16 pro", existing)).toBe("emulators.create.nameTaken");
    expect(validateEmulatorName("ios", "iPhone 17", existing)).toBeNull();
  });

  test("names are bounded", () => {
    const long = "a".repeat(MAX_EMULATOR_NAME_LENGTH + 1);
    expect(validateEmulatorName("android", long, [])).toBe("emulators.create.nameTooLong");
    expect(validateEmulatorName("android", "a".repeat(MAX_EMULATOR_NAME_LENGTH), [])).toBeNull();
  });
});
