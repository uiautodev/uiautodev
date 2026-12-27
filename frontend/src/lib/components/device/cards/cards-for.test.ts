// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import { cardsFor } from "./cards-for";

test("android and legacy myt devices put the device connect card first", () => {
  for (const platform of ["android", "myt"]) {
    const cards = cardsFor(platform, true, true);
    expect(cards[0]).toBe("deviceConnect");
    expect(cards).toContain("appInstall");
  }
});

test("ios puts the device connect card first and keeps the install card", () => {
  const cards = cardsFor("ios", true, true);
  expect(cards[0]).toBe("deviceConnect");
  expect(cards).toContain("appInstall");
});

test("harmony and demo devices never get the device connect card", () => {
  expect(cardsFor("harmony", true, true)).not.toContain("deviceConnect");
  expect(cardsFor("demo", true, true)).toEqual([]);
});

test("optional cards follow the platform support flags", () => {
  expect(cardsFor("android", false, false)).not.toContain("location");
  expect(cardsFor("android", true, false)).toContain("location");
  expect(cardsFor("android", false, true)).toContain("language");
  expect(cardsFor("ios", false, true)).toEqual(["deviceConnect", "appInstall", "language"]);
});
