// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

// With many plugin tabs the strip used to grow past the pane and the rightmost
// tabs could not be reached. It now scrolls horizontally and a mouse wheel pans
// it, while still fitting the tabs when the pane is wide enough.
test("the device tab strip scrolls when its tabs do not fit", async () => {
  const source = await Bun.file(new URL("./CardsContainer.svelte", import.meta.url)).text();

  expect(source).toContain('import { scrollTabsOnWheel } from "$lib/utils/scroll-tabs";');
  expect(source).toContain("device-tabs-scroll");
  expect(source).toContain("w-fit max-w-full");
  expect(source).toContain("overflow-x-auto");
  expect(source).toContain("overflow-y-hidden");
  expect(source).toContain("onwheel={scrollTabsOnWheel}");
  // Hidden scrollbar keeps the fixed h-9 strip from collapsing on Windows.
  expect(source).toContain("scrollbar-width: none");
});

test("the active tab is revealed after restoring a plugin tab", async () => {
  const source = await Bun.file(new URL("./CardsContainer.svelte", import.meta.url)).text();

  expect(source).toContain("bind:ref={tabsList}");
  expect(source).toContain('data-slot="tabs-trigger"');
  expect(source).toContain("revealActiveTab(list, value)");
  // The strip and its tabs must be measured in the same viewport coordinates;
  // offsetLeft is relative to the outer padded pane and over-scrolls the list.
  expect(source).toContain("list.getBoundingClientRect()");
  expect(source).toContain("active.getBoundingClientRect()");
  expect(source).not.toContain("active.offsetLeft");
});

test("the location and language cards follow their support flags", async () => {
  const source = await Bun.file(new URL("./CardsContainer.svelte", import.meta.url)).text();
  expect(source).toContain('import { cardsFor, type DeviceCardKey } from "../cards/cards-for";');
  expect(source).toContain("supportsDeviceLocation(platform, deviceId, props, deviceType)");
  expect(source).toContain("supportsDeviceLanguage(platform, deviceId, props, deviceType)");
  expect(source).toContain("cardsFor(platform, locationSupported, languageSupported)");
});

test("the device connect card only loads while the common tab is active", async () => {
  const source = await Bun.file(new URL("./CardsContainer.svelte", import.meta.url)).text();
  expect(source).toContain('import DeviceConnect from "../cards/DeviceConnect.svelte";');
  expect(source).toContain('key === "deviceConnect"');
  expect(source).toContain('active={tabValue.current === "common"}');
  // iOS vphone and native-control devices have no endpoint, so the card is
  // filtered out even though the base iOS card list includes it.
  expect(source).toContain("supportsDeviceConnect(platform, deviceType, props)");
  expect(source).toContain('key !== "deviceConnect" || connectSupported');
});

test("the common tab lays cards out in a responsive two-column grid", async () => {
  const source = await Bun.file(new URL("./CardsContainer.svelte", import.meta.url)).text();
  expect(source).toContain('<TabContent value="common" class="common-cards">');
  expect(source).toContain(":global(.common-cards)");
  expect(source).toContain("grid-template-columns: repeat(2, minmax(0, 1fr))");
  expect(source).toContain("@container (width >= 640px)");
});

test("the terminal tab is offered for remote android, harmony and myt devices", async () => {
  const source = await Bun.file(new URL("./CardsContainer.svelte", import.meta.url)).text();
  expect(source).toContain('platform === "android" || platform === "harmony" || platform === "myt"');
  expect(source).not.toContain("&& !remote");
});

test("MYT cloud phones are identified by device_type under the android platform", async () => {
  const source = await Bun.file(new URL("./CardsContainer.svelte", import.meta.url)).text();
  expect(source).toContain('const isMyT = $derived(deviceType === "myt" || platform === "myt");');
  expect(source).toContain('const pluginPlatform = $derived(isMyT ? "myt" : platform);');
  expect(source).toContain("platform: pluginPlatform");
  expect(source).toContain("supportsDeviceLocation(platform, deviceId, props, deviceType)");
  expect(source).toContain("supportsDeviceLanguage(platform, deviceId, props, deviceType)");
  expect(source).toContain("{#if isMyT}");
});
