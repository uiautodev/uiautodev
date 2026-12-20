// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import {
  DEFAULT_VIDEO_CLARITY,
  VIDEO_CLARITIES,
  androidStreamLimits,
  clarityBadge,
  clarityDetail,
  findVideoClarity,
} from "./clarity";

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

test("android stream limits treat maxSize/maxFps as upper bounds", () => {
  const [hd, standard, smooth] = VIDEO_CLARITIES;
  // Default device page: the 2048/30 defaults stay in force for original quality.
  expect(androidStreamLimits(hd, 2048, 30)).toEqual({ maxSize: 2048, maxFps: 30, videoBitRate: undefined });
  expect(androidStreamLimits(standard, 2048, 30)).toEqual({
    maxSize: 1080,
    maxFps: 30,
    videoBitRate: 4_000_000,
  });
  expect(androidStreamLimits(smooth, 2048, 30)).toEqual({
    maxSize: 720,
    maxFps: 15,
    videoBitRate: 2_000_000,
  });
  // Multi-device focused preview: explicit 1024/30 must never be dropped or
  // widened by the default hd preset, and a preset only tightens it.
  expect(androidStreamLimits(hd, 1024, 30)).toEqual({ maxSize: 1024, maxFps: 30, videoBitRate: undefined });
  expect(androidStreamLimits(standard, 1024, 30)).toEqual({
    maxSize: 1024,
    maxFps: 30,
    videoBitRate: 4_000_000,
  });
  expect(androidStreamLimits(smooth, 1024, 30)).toEqual({
    maxSize: 720,
    maxFps: 15,
    videoBitRate: 2_000_000,
  });
});

test("android screen persists clarity and sends stream parameters", async () => {
  const source = await Bun.file(new URL("./screen-android.svelte", import.meta.url)).text();
  expect(source).toContain("uiautodev:video-clarity:");
  expect(source).toContain("findVideoClarity(savedClarity.current)");
  expect(source).toContain("androidStreamLimits(clarity, maxSize, maxFps)");
  expect(source).toContain('params.set("video_bit_rate"');
  expect(source).toContain("clarityPicker");
  expect(source).toContain("videoClarity={savedClarity.current}");
  expect(source).toContain("onVideoClarityChange={setVideoClarity}");
});

test("clarity dialog shows only the bitrate on iOS", () => {
  const [, standard, smooth] = VIDEO_CLARITIES;
  const standardDetail = clarityDetail(standard, "ios");
  expect(standardDetail.key).toBe("screen.clarityDialog.bitrateDetail");
  expect(standardDetail.bitrate).toBe(4);
  expect(clarityDetail(smooth, "ios")).toEqual({ key: "screen.clarityDialog.bitrateDetail", bitrate: 2 });
  expect(clarityDetail(VIDEO_CLARITIES[0], "ios").key).toBe("screen.clarityDialog.iosHdDetail");
  // Android keeps the resolution/fps/bitrate summary.
  expect(clarityDetail(standard, "android").key).toBe("screen.clarityDialog.standardDetail");
  expect(clarityDetail(VIDEO_CLARITIES[0], "android").key).toBe("screen.clarityDialog.hdDetail");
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
    for (const key of [
      "title",
      "description",
      "smooth",
      "standard",
      "hd",
      "smoothDetail",
      "standardDetail",
      "hdDetail",
      "bitrateDetail",
      "iosHdDetail",
      "cancel",
      "apply",
    ]) {
      expect(messages.screen.clarityDialog[key]).toBeTruthy();
    }
  }
});
