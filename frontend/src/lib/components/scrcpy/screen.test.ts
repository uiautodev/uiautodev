// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";

// On WebKit (the macOS desktop webview) the canvas wrapper is a flex item that
// fills the free width instead of shrinking to the height-constrained portrait
// video, so a wide empty strip appears around the screen. Pinning the wrapper's
// aspect ratio to the video makes it hug the canvas in every engine; keep that
// binding on the wrapper element.
test("canvas wrapper keeps the portrait video aspect ratio", async () => {
  const source = await Bun.file(new URL("./screen.svelte", import.meta.url)).text();
  // The wrapper now renders through the context-menu trigger's child snippet,
  // so match the spread element that carries the canvas layout classes.
  const wrapperTag = source.match(/\{\.\.\.props\}\s*class="relative flex max-h-full[^"]*"[\s\S]*?>/)?.[0] ?? "";
  expect(wrapperTag).toContain("style:aspect-ratio");
  expect(wrapperTag).toContain("isPortrait");
  expect(wrapperTag).toContain("screenWidth");
  expect(wrapperTag).toContain("screenHeight");
  // Without items-center the flex item stretches to the row height, so a
  // landscape stream is drawn letterboxed inside a portrait-shaped box.
  expect(wrapperTag).toContain("items-center");
});

// WebKit only constrains the canvas when the whole height chain is definite.
// Keep the column between the screen header and the canvas full height and the
// row that holds the canvas flexible, otherwise the desktop app leaves a large
// empty band above and below a portrait screen while Chromium looks fine.
test("screen body keeps a definite height chain", async () => {
  const source = await Bun.file(new URL("./screen.svelte", import.meta.url)).text();
  const mainTag = source.match(/<main class="[^"]*"[\s\S]*?>/)?.[0] ?? "";
  expect(mainTag).toContain("flex-1");
  expect(mainTag).toContain("min-h-0");
  expect(mainTag).toContain("flex-col");

  const bodyTag = source.match(/<div class="flex h-full min-h-0 w-full flex-col"[\s\S]*?>/)?.[0] ?? "";
  expect(bodyTag).not.toBe("");

  // The row holds the toolbar and the canvas column. The column stretches to
  // the full row height so the canvas keeps its definite height chain.
  const canvasRowTag = source.match(/<div class="relative flex min-h-0 w-full flex-1[^"]*"[\s\S]*?>/)?.[0] ?? "";
  expect(canvasRowTag).toContain("items-stretch");

  const canvasColumnTag = source.match(/<div class="flex min-h-0 min-w-0 items-center[^"]*"[\s\S]*?>/)?.[0] ?? "";
  expect(canvasColumnTag).toContain("justify-center");
  expect(canvasColumnTag).toContain("canvasColumnClass");
});

// Dropping a package onto the screen must only be offered for devices that can
// install apps and accept control; the same drop target is what the Wails
// runtime looks for when it resolves a native file drop.
test("screen exposes a package drop target for controllable devices", async () => {
  const source = await Bun.file(new URL("./screen.svelte", import.meta.url)).text();
  expect(source).toContain("appPackageExtension(platform)");
  expect(source).toContain("data-file-drop-target={canInstallDropped");
  expect(source).toContain("data-device-id={canInstallDropped ? deviceId");
  expect(source).toContain("ondrop={handleDrop}");
  expect(source).toContain("await installDeviceApp(deviceId, file");
  expect(source).toContain("isPackageFile(candidate.name)");
  // Text, link and image drags carry no files; they must not show the overlay
  // or report an invalid package.
  expect(source).toContain('dataTransfer.types).includes("Files")');
  // The desktop handles the drop natively; HTML5 drop must not install twice.
  expect(source).toContain("!nativeDrop");
  expect(source).toContain('Events.On("app-install-dropped"');
  // Task updates must still clear an installing spinner after the screen
  // becomes read-only or enters dump mode.
  expect(source).toContain('if (data.status === "queued")');
  expect(source).toContain('if (data.status === "running")');
  expect(source).toContain("if (!canInstallDropped) return;");
});

test("platform screens pass their package format to the drop target", async () => {
  const cases = [
    ["screen-android.svelte", "android"],
    ["screen-ios.svelte", "ios"],
    ["screen-harmony.svelte", "harmony"],
  ] as const;
  for (const [file, platform] of cases) {
    const source = await Bun.file(new URL(file, import.meta.url)).text();
    expect(source).toContain(`platform="${platform}"`);
  }
});

// vphone touches are streamed over the screen websocket as down/move/up
// events so the virtual finger follows the pointer while it is still moving,
// instead of waiting for pointerup and replaying a whole swipe.
test("ios live view streams vphone touches over the screen websocket", async () => {
  const source = await Bun.file(new URL("./screen-ios.svelte", import.meta.url)).text();
  expect(source).toContain("streamTouch = false");
  expect(source).toContain('type: "touch"');
  expect(source).toContain("screenWidth, screenHeight");
  expect(source).toContain("controlSocket.send(JSON.stringify(message))");
  const devicePage = await Bun.file(new URL("../../../routes/device/[id]/+page.svelte", import.meta.url)).text();
  expect(devicePage).toContain("streamTouch={device?.props.stream_touch === true}");
  expect(devicePage).toContain("vphone={device?.props.vphone === true}");
  expect(devicePage).toContain("recents={device?.props.recents === true}");
  expect(devicePage).toContain("powerButton={device?.props.power_button === true}");
  const embedPage = await Bun.file(new URL("../../../routes/device/[id]/embed/+page.svelte", import.meta.url)).text();
  expect(embedPage).toContain("streamTouch={device.props.stream_touch === true}");
  expect(embedPage).toContain("vphone={device.props.vphone === true}");
  expect(embedPage).toContain("recents={device.props.recents === true}");
  expect(embedPage).toContain("powerButton={device.props.power_button === true}");
});

// iOS has no dedicated recents key, so the toolbar exposes recents and power
// only when the backend reports those capabilities, and recents is sent as a
// double Home press by the backend.
test("ios screen enables recents and power from device capability props", async () => {
  const source = await Bun.file(new URL("./screen-ios.svelte", import.meta.url)).text();
  expect(source).toContain("recents = false");
  expect(source).toContain("powerButton = false");
  expect(source).toContain("AndroidKeyCode.AndroidAppSwitch");
  expect(source).toContain("AndroidKeyCode.Power");
  expect(source).toContain("{supportedKeys}");
});

// A streaming touch that already sent down must be released when the pointer
// is cancelled or its capture is lost (window blur), otherwise the guest
// keeps the virtual finger pressed. Cancel is mapped per platform: streaming
// handlers deliver an up, the tap/swipe replay path ignores it.
test("screen releases a pressed touch on pointercancel and lost capture", async () => {
  const source = await Bun.file(new URL("./screen.svelte", import.meta.url)).text();
  expect(source).toContain('case "pointercancel":');
  expect(source).toContain("if (!touchPressed) return;");
  expect(source).toContain("let touchPressed = false;");
  expect(source).toContain("action === AndroidMotionEventAction.Down");
  expect(source).toContain("action === AndroidMotionEventAction.Up || action === AndroidMotionEventAction.Cancel");
  const lostCapture = source.slice(
    source.indexOf("function handleLostPointerCapture"),
    source.indexOf("function handlePointer"),
  );
  expect(lostCapture).toContain("if (!touchPressed) return;");
  expect(lostCapture).toContain("action: AndroidMotionEventAction.Cancel");
  expect(lostCapture).toContain("pointerX: lastTouchX");

  const ios = await Bun.file(new URL("./screen-ios.svelte", import.meta.url)).text();
  expect(ios).toContain("case AndroidMotionEventAction.Cancel:");
  // Non-vphone iOS replays a tap/swipe on Up; a cancelled pointer must not.
  expect(ios).toContain("if (message.action === AndroidMotionEventAction.Cancel)");
  const harmony = await Bun.file(new URL("./screen-harmony.svelte", import.meta.url)).text();
  expect(harmony).toContain("case AndroidMotionEventAction.Cancel:");
  const android = await Bun.file(new URL("./screen-android.svelte", import.meta.url)).text();
  expect(android).toContain("message.action === AndroidMotionEventAction.Cancel ? AndroidMotionEventAction.Up");
});

// vphone streaming touches must not replay partial down/move/up sequences after
// a socket drop: when the socket is not open no down is sent, later moves and
// ups are ignored until a fresh down succeeds, and closing or remounting the
// view resets the gesture so a reconnect cannot finish a stale one.
test("ios live view drops partial streamed touches when the socket is not open", async () => {
  const ios = await Bun.file(new URL("./screen-ios.svelte", import.meta.url)).text();
  expect(ios).toContain("function sendControl(message: Record<string, unknown>): boolean");
  expect(ios).toContain("let touchSent = false;");
  expect(ios).toContain('if (action !== "down" && !touchSent) return;');
  expect(ios).toContain("const sent = sendControl(");
  expect(ios).toContain("touchSent = sent;");
  expect(ios).toContain('} else if (action === "up" || !sent) {');
  expect(ios).toContain("touchSent = false;");
  expect(ios).toContain("controlSocket = undefined;");
  // Resetting the gesture on socket close and unmount keeps a reconnect from
  // sending move/up without a matching down.
  const closeBlock = ios.slice(ios.indexOf("socket.onclose"), ios.indexOf("}),", ios.indexOf("socket.onclose")));
  expect(closeBlock).toContain("touchSent = false;");
  const unmount = ios.slice(ios.indexOf("controller.start()"), ios.indexOf("function reconnect()"));
  expect(unmount).toContain("touchSent = false;");
});

// Dropping a file on a screen that cannot install it (readonly, dump, demo)
// must still block the browser default, otherwise the SPA navigates to the
// local file instead of just ignoring the drop. The Wails runtime handles this
// itself, so the guard is web-only and runs before the installability check.
test("screen blocks file drag defaults even when it cannot install", async () => {
  const source = await Bun.file(new URL("./screen.svelte", import.meta.url)).text();
  const dragEnter = source.slice(source.indexOf("function handleDragEnter"), source.indexOf("function handleDragOver"));
  const dragOver = source.slice(source.indexOf("function handleDragOver"), source.indexOf("function handleDragLeave"));
  const drop = source.slice(source.indexOf("async function handleDrop"), source.indexOf("function updateCursor"));

  for (const handler of [dragEnter, dragOver, drop]) {
    expect(handler).toContain("if (!isFileDrag(e.dataTransfer)) return;");
    expect(handler).toContain("if (!nativeDrop)");
    expect(handler.indexOf("e.preventDefault();")).toBeGreaterThan(-1);
    expect(handler.indexOf("e.preventDefault();")).toBeLessThan(handler.indexOf("if (!browserDrop"));
  }
  expect(dragOver).toContain('e.dataTransfer.dropEffect = "none"');
});

test("screen shares the desktop task status list", async () => {
  const source = await Bun.file(new URL("./screen.svelte", import.meta.url)).text();
  expect(source).toContain("type TaskStatus");
  const schemas = await Bun.file(new URL("../../api/schemas.ts", import.meta.url)).text();
  expect(schemas).toContain("TASK_STATUS_LIST");
});

// A task can age out of the in-memory task table (retention or a server
// restart). That 404 must end polling as "no longer tracked" instead of being
// reported as an install failure, and polling must have a deadline.
test("screen stops following an untracked install task", async () => {
  const source = await Bun.file(new URL("./screen.svelte", import.meta.url)).text();
  expect(source).toContain("installPollTimeoutMs");
  expect(source).toContain("status === 404");
  expect(source).toContain('$t("screen.drop.untracked")');
});

// The device keys and the screen tools live in one vertical toolbar on the left
// edge of the screen. The bottom nav bar is gone, and the toolbar is rendered
// before the canvas so it reads as the left side of the phone.
test("screen keeps one toolbar on the left of the canvas", async () => {
  const source = await Bun.file(new URL("./screen.svelte", import.meta.url)).text();
  expect(source).toContain("data-screen-toolbar");
  expect(source).toContain("{@render toolbar()}");
  expect(source.indexOf("{@render toolbar()}")).toBeLessThan(source.indexOf("{@render canvasWrapper()}"));
  // Every hardware key, the volume pair included, is part of the toolbar.
  for (const key of ["AndroidBack", "AndroidHome", "AndroidAppSwitch", "Power", "VolumeUp", "VolumeDown"]) {
    expect(source).toContain(`AndroidKeyCode.${key}`);
  }
  // The old bottom bar and the per-pane split are gone for good.
  expect(source).not.toContain("navToolbar");
  expect(source).not.toContain("navInHeader");
  expect(source).not.toContain("registerScreenControl");
  // Group-control thumbnails opt out; the focused screen keeps the toolbar.
  expect(source).toContain("showToolbar");
  const multiDevice = await Bun.file(new URL("../../../routes/multi-device/+page.svelte", import.meta.url)).text();
  expect(multiDevice).toContain("showToolbar={false}");
  // The toolbar is the only entry point for crop and the encoder, so a narrow
  // pane must not hide it (the old bottom bar did that) and the dead hasToolbar
  // prop must not linger next to showToolbar.
  expect(source).not.toContain("isTiny");
  expect(source).not.toContain("hasToolbar");
  expect(source).toContain("toolbarShown");
  // A height-bound portrait video must not push the toolbar to the pane edge in
  // a wide pane, and a landscape video must not fill the row either: both
  // orientations cap the column at the width left of the toolbar.
  expect(source).toContain("max-w-[calc(100%-2.75rem)]");
  expect(source).toContain("max-w-[calc(100%-5.5rem)]");
});

// All fourteen buttons need about 490px of height, which the vertical device
// layout does not give them. The keys and the tools then split into two
// columns, so copy and record stay visible without scrolling the 40px column.
test("short panes split the toolbar into two columns", async () => {
  const source = await Bun.file(new URL("./screen.svelte", import.meta.url)).text();
  expect(source).toContain("toolbarTwoColumns");
  expect(source).toMatch(/toolbarTwoColumns = \$derived\(blockSize\.height > 0 && blockSize\.height < \d+\)/);
  expect(source).toContain("{@render toolbarKeyButtons()}");
  expect(source).toContain("{@render toolbarTools()}");
  // The compact size keeps the taller tools column inside a short pane.
  expect(source).toContain('toolbarTwoColumns ? "size-7" : "size-8"');
});

// The toolbar moved back out of the "common" tab, so that tab must not render
// an empty card where it used to be.
test("the common tab no longer renders a screen controls card", async () => {
  const cards = await Bun.file(new URL("../device/containers/CardsContainer.svelte", import.meta.url)).text();
  expect(cards).not.toContain("ScreenControls");
});

// The canvas sits inside a shadcn context-menu trigger so a right click opens
// the quick-action menu instead of being injected into the device. The canvas
// must keep the native menu suppressed (bits-ui calls preventDefault itself)
// and the pointer handler must not cancel the menu's own pointerdown.
test("screen opens the quick-action menu on right click", async () => {
  const source = await Bun.file(new URL("./screen.svelte", import.meta.url)).text();
  expect(source).toContain("<ContextMenu.Root bind:open={menuOpen}>");
  expect(source).toContain("<ContextMenu.Trigger>");
  expect(source).toContain("<ScreenContextMenu");
  // The right-button pointerdown must reach the menu trigger untouched.
  const handlePointer = source.slice(source.indexOf("function handlePointer"), source.indexOf("function handleWheel"));
  expect(handlePointer).toMatch(/if \(e\.button === 2\) \{\s*return;/);
  // A left click on the screen dismisses the open menu without becoming a tap;
  // the rest of that gesture is swallowed so no stray Up/Hover reaches the device.
  expect(handlePointer).toMatch(/if \(menuOpen && e\.button === 0\)/);
  expect(handlePointer).toContain("dismissPointer = true");
  expect(handlePointer).toContain("if (dismissPointer)");
  // The old right-click = Back shortcut must be gone with the menu in place.
  expect(source).not.toContain("function onRightClick");
  expect(handlePointer).not.toContain("onRightClick()");
  // Copy and recording are shared helpers, not duplicated menu-only logic.
  expect(source).toContain("copyScreenshotToClipboard");
  expect(source).toContain("toggleScreenRecording");
  expect(source).toContain('$t("screen.toolbar.copyFailed")');
  expect(source).toContain("canCopyScreenshot={!!screenHandler.snapshot || !!canvasEl}");
  const recordButton = await Bun.file(new URL("./button-record.svelte", import.meta.url)).text();
  expect(recordButton).toContain("toggleScreenRecording");
  const copyButton = await Bun.file(new URL("./button-copy-screenshot.svelte", import.meta.url)).text();
  expect(copyButton).toContain("copyScreenshotToClipboard");

  const menu = await Bun.file(new URL("./screen-context-menu.svelte", import.meta.url)).text();
  for (const key of ["screen.toolbar.back", "screen.toolbar.home", "screen.toolbar.recents", "screen.toolbar.power"]) {
    expect(menu).toContain(`$t("${key}")`);
  }
  expect(menu).toContain('$t("screen.toolbar.copyScreenshot")');
  expect(menu).toContain('$t("screen.toolbar.startRecording")');
  expect(menu).toContain('$t("screen.toolbar.stopRecording")');
  expect(menu).toContain('$t("screen.toolbar.freeze")');
  expect(menu).toContain('$t("screen.toolbar.dump")');
  expect(menu).toContain("supportedKeys.includes(keyCode)");
  // The menu starts directly with the actions; there is no heading/label.
  expect(menu).not.toContain("ContextMenu.Label");
  expect(menu).not.toContain("screen.contextMenu");
});

// VideoDecoder output frames must be closed even when the page is backgrounded:
// deferring draw/close to requestAnimationFrame stalls in hidden tabs and leaks
// decoder frames. Resizing the canvas must apply synchronously and always close.
test("ios video frames are closed synchronously", async () => {
  const ios = await Bun.file(new URL("./screen-ios.svelte", import.meta.url)).text();
  expect(ios).toContain('import { flushSync } from "svelte";');
  const draw = ios.slice(ios.indexOf("function drawVideoFrame"), ios.indexOf("const controller"));
  expect(draw).toContain("flushSync()");
  expect(draw).toContain("finally");
  expect(draw).toContain("frame.close()");
  expect(draw).not.toContain("requestAnimationFrame(");
});
