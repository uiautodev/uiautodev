// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import { DEFAULT_VIDEO_CLARITY, VIDEO_CLARITIES, clarityBadge, findVideoClarity } from "./clarity";

test("video clarity presets cap lower qualities and default to original", () => {
  expect(VIDEO_CLARITIES.map((option) => option.id)).toEqual(["hd", "standard", "smooth"]);
  const [hd, standard, smooth] = VIDEO_CLARITIES;
  expect(DEFAULT_VIDEO_CLARITY).toBe("hd");
  expect(hd.maxSize).toBeUndefined();
  expect(hd.maxFps).toBeUndefined();
  expect(hd.videoBitRate).toBeUndefined();
  expect(smooth.maxSize).toBeLessThan(standard.maxSize);
  expect(smooth.videoBitRate).toBeLessThan(standard.videoBitRate);
  expect(findVideoClarity("smooth")).toBe(smooth);
  expect(findVideoClarity(null)).toBeUndefined();
});

test("android screen persists clarity and sends stream parameters", async () => {
  const source = await Bun.file(new URL("./screen-android.svelte", import.meta.url)).text();
  expect(source).toContain("uiautodev:video-clarity:");
  expect(source).toContain("findVideoClarity(savedClarity.current)");
  expect(source).toContain('params.set("video_bit_rate"');
  expect(source).toContain("if (clarity?.maxSize)");
  expect(source).toContain("if (clarity?.maxFps)");
  expect(source).toContain("clarityPicker");
  expect(source).toContain("videoClarity={savedClarity.current}");
  expect(source).toContain("onVideoClarityChange={setVideoClarity}");
});

test("screen toolbar exposes the clarity dialog", async () => {
  const source = await Bun.file(new URL("./screen.svelte", import.meta.url)).text();
  expect(source).toContain('$t("screen.toolbar.clarity")');
  expect(source).toContain("<ClarityDialog");
  expect(source).toContain("clarityPicker");
  expect(source).toContain("clarityBadge");
  expect(source).toContain("DEFAULT_VIDEO_CLARITY");

  const dialog = await Bun.file(new URL("./clarity-dialog.svelte", import.meta.url)).text();
  expect(dialog).toContain("option.badge");
  expect(dialog).not.toContain("clarityDialog.default");
  expect(clarityBadge("hd")).toBe("HQ");
  expect(clarityBadge("standard")).toBe("SD");
  expect(clarityBadge("smooth")).toBe("LQ");

  const ios = await Bun.file(new URL("./screen-ios.svelte", import.meta.url)).text();
  expect(ios).toContain("uiautodev:video-clarity:");
  expect(ios).toContain('params.set("bitrate"');
  expect(ios).toContain("clarityPicker={showToolbar}");
});

test("clarity dialog labels exist in both locales", async () => {
  for (const locale of ["zh-CN", "en"]) {
    const messages = await Bun.file(new URL(`../../i18n/locales/${locale}.json`, import.meta.url)).json();
    expect(messages.screen.toolbar.clarity).toBeTruthy();
    for (const key of ["title", "description", "smooth", "standard", "hd", "smoothDetail", "standardDetail", "hdDetail", "cancel", "apply"]) {
      expect(messages.screen.clarityDialog[key]).toBeTruthy();
    }
  }
});
