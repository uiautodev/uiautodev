<script lang="ts">
  import {
    AndroidKeyEventAction,
    AndroidKeyEventMeta,
    AndroidKeyCode,
    AndroidMotionEventAction,
    AndroidMotionEventButton,
  } from "@yume-chan/scrcpy";
  import * as Tooltip from "$lib/components/ui/tooltip/index.js";
  import { useElementSize } from "$lib/utils/size.svelte";
  import { getTask, getWindowSize, installDeviceApp } from "$lib/api/api";
  import { appPackageExtension, type Task, type TaskStage, type TaskStatus } from "$lib/api/schemas";
  import { isWailsEnv } from "$lib/wails-env";
  import Separator from "$lib/components/ui/separator/separator.svelte";
  import { Spinner } from "$lib/components/ui/spinner";
  import { deviceStore } from "$lib/stores/device.svelte";
  import { hoverStore } from "$lib/stores/hover.svelte";
  import { emitScreenTap } from "$lib/stores/screen-events.js";
  import { onDestroy, onMount } from "svelte";
  import { t } from "svelte-i18n";
  import { type ScreenHandler, type ScreenConnectionStatus } from "./types";
  import { ConnectionStatus } from "$lib/hooks/connection";
  import { clamp } from "./utils";
  import {
    ArrowLeft,
    House,
    Menu,
    ListTree,
    MousePointer2,
    Eye,
    CircleStop,
    Snowflake,
    Power,
    Lightbulb,
    LightbulbOff,
    Link,
    Unlink,
    Upload,
    Volume1,
    Volume2,
    Crop,
    BrushCleaning,
    Cpu,
  } from "lucide-svelte";
  import RotatePhone from "$lib/components/icons/rotatephone.svelte";
  import ButtonCopyScreenshot from "./button-copy-screenshot.svelte";
  import ButtonRecord from "./button-record.svelte";
  import { copyScreenshotToClipboard } from "./copy-screenshot.js";
  import ButtonTooltip from "./button-tooltip.svelte";
  import CropDialog from "./crop-dialog.svelte";
  import EncoderDialog from "./encoder-dialog.svelte";
  import ClarityDialog from "./clarity-dialog.svelte";
  import { clarityBadge, DEFAULT_VIDEO_CLARITY, type VideoClarityId } from "./clarity";
  import ScreenContextMenu from "./screen-context-menu.svelte";
  import * as ContextMenu from "$lib/components/ui/context-menu/index.js";
  import type { VideoEncoderSelection } from "./types.js";
  import DumpMode from "./modes/dump-mode.svelte";
  import { getScreenMode, setScreenMode, ScreenMode } from "$lib/stores/screen-mode.svelte";
  import { resetScreenRecording, screenRecording, toggleScreenRecording } from "$lib/stores/screen-control.svelte";
  import { relativePoint, videoPoint } from "./coords";

  interface ScreenProps {
    name?: string;
    deviceId: string;
    // The device platform decides which dropped package format is installable.
    platform?: string;
    sizeLimit?: string;
    message?: string;
    screenHandler: ScreenHandler;
    screenWidth: number;
    screenHeight: number;
    cropValue?: string;
    wsURL?: string;
    // Group-control thumbnails share a device with the focused screen; only the
    // focused one shows the toolbar, so a thumb keeps its whole area for video.
    showToolbar?: boolean;
    // The embed route is iframed into third-party pages and only shows video.
    showHeader?: boolean;
    supportedKeys?: AndroidKeyCode[];
    status?: ScreenConnectionStatus;
    retrySeconds?: number;
    // Why the last attempt failed, shown while waiting for the next retry.
    statusDetail?: string;
    reconnect?: () => void;
    encoderPicker?: boolean;
    errorMessage?: string;
    videoEncoder?: VideoEncoderSelection | null;
    onVideoEncoderChange?: (value: VideoEncoderSelection | null) => void;
    clarityPicker?: boolean;
    videoClarity?: VideoClarityId;
    onVideoClarityChange?: (value: VideoClarityId) => void;
    [key: string]: any;
  }

  // The left toolbar lists the device keys next to the app tools: the hardware
  // keys read top-to-bottom like the edge of a phone, and the tool buttons keep
  // the screen and its controls inside one pane.
  const keyButtons = $derived([
    { keyCode: AndroidKeyCode.AndroidBack, tooltip: $t("screen.toolbar.back"), icon: ArrowLeft },
    { keyCode: AndroidKeyCode.AndroidHome, tooltip: $t("screen.toolbar.home"), icon: House },
    { keyCode: AndroidKeyCode.AndroidAppSwitch, tooltip: $t("screen.toolbar.recents"), icon: Menu },
    { keyCode: AndroidKeyCode.Power, tooltip: $t("screen.toolbar.power"), icon: Power },
    { keyCode: AndroidKeyCode.VolumeUp, tooltip: $t("screen.toolbar.volumeUp"), icon: Volume2 },
    { keyCode: AndroidKeyCode.VolumeDown, tooltip: $t("screen.toolbar.volumeDown"), icon: Volume1 },
  ]);

  const allKeyButtons = [
    AndroidKeyCode.AndroidBack,
    AndroidKeyCode.AndroidHome,
    AndroidKeyCode.AndroidAppSwitch,
    AndroidKeyCode.Power,
    AndroidKeyCode.VolumeUp,
    AndroidKeyCode.VolumeDown,
  ];

  let {
    name: deviceName = "",
    deviceId,
    platform = "",
    sizeLimit = "",
    message = "",
    control = $bindable(true),
    class: externalClass = "",
    screenHandler,
    supportedKeys: supportedKeys = allKeyButtons,
    screenWidth,
    screenHeight,
    cropValue = $bindable(""),
    wsURL = "",
    showToolbar = true,
    showHeader = true,
    status = "connected",
    retrySeconds = 0,
    statusDetail = "",
    reconnect,
    encoderPicker = false,
    errorMessage = "",
    videoEncoder = null,
    onVideoEncoderChange,
    clarityPicker = false,
    videoClarity = DEFAULT_VIDEO_CLARITY,
    onVideoClarityChange,
    ...restProps
  }: ScreenProps = $props();

  let canvasEl: HTMLCanvasElement | undefined = $state();
  let pasteInput: HTMLInputElement | undefined = $state();
  let ctrlPressed = $state(false);
  let tapFlash = $state(false);
  let tapFlashTimer: ReturnType<typeof setTimeout> | undefined;
  let menuOpen = $state(false);
  // A left click that dismisses the open menu must not become a device tap,
  // including its pointerup; the flag swallows the rest of that gesture.
  let dismissPointer = false;

  // Whether the device-side finger is currently pressed and where it last was.
  // The lostpointercapture fallback below uses both to release it when the
  // window loses focus mid-drag (that event carries no coordinates); pointerup
  // and pointercancel clear the flag so a normal release never double-fires.
  let touchPressed = false;
  let lastTouchX = 0;
  let lastTouchY = 0;

  // Ring cursor state, in viewport coordinates. The ring replaces the hidden
  // system cursor so it can be drawn inside the phone screen and clamped to its
  // edges while the pointer is dragged outside. Viewport coordinates keep the
  // ring aligned with the canvas even when the canvas is centered inside a
  // larger pane.
  let cursorX = $state(0);
  let cursorY = $state(0);
  let cursorVisible = $state(false);
  let cursorDragging = $state(false);

  onDestroy(() => {
    if (tapFlashTimer) clearTimeout(tapFlashTimer);
    tapFlashTimer = undefined;
    if (installNoticeTimer) clearTimeout(installNoticeTimer);
    installNoticeTimer = undefined;
  });
  const blockSize = useElementSize();
  const canvasSize = useElementSize();

  let isPortrait = $derived(screenHeight >= screenWidth);
  let wrapperStyle = $derived(isPortrait ? `width: ${sizeLimit};` : `height: ${sizeLimit};`);
  // The toolbar is the only entry point for crop and the encoder, so it never
  // hides for a narrow pane; only thumbnails opt out through showToolbar.
  let toolbarShown = $derived(showToolbar);
  // All fourteen buttons need about 490px of height. A short pane (the vertical
  // device layout, a short window) splits the keys and the tools into two
  // columns so copy and record stay visible without scrolling, and uses the
  // compact button size to fit the remaining height.
  let toolbarTwoColumns = $derived(blockSize.height > 0 && blockSize.height < 530);
  let toolbarButtonClass = $derived(toolbarTwoColumns ? "size-7" : "size-8");
  // Both orientations use a shrink-to-fit column so the toolbar sits next to the
  // screen instead of at the pane edge: a height-bound portrait video would stay
  // centered in a full-width column, and a landscape video would fill the whole
  // pane, pushing the toolbar away. 2.75rem is one w-10 toolbar column plus the
  // row gap; two columns (w-10 + gap-1 + w-10) plus the row gap need 5.5rem.
  let canvasColumnClass = $derived(
    !toolbarShown
      ? "flex-1"
      : toolbarTwoColumns
        ? "flex-initial max-w-[calc(100%-5.5rem)]"
        : "flex-initial max-w-[calc(100%-2.75rem)]",
  );
  let mode = $derived(getScreenMode(deviceId));
  let recording = $derived(mode === ScreenMode.Recording);
  let controlsEnabled = $derived(
    control && mode !== ScreenMode.Readonly && !deviceStore.dumpImage && !deviceStore.node,
  );
  let packageExtension = $derived(appPackageExtension(platform));
  // Both the web build and the desktop webview accept drops, but the desktop
  // gets native paths through Wails, so only one route may install a file.
  const nativeDrop = isWailsEnv();
  let canInstallDropped = $derived(controlsEnabled && !!packageExtension);
  let browserDrop = $derived(canInstallDropped && !nativeDrop);
  let dropActive = $state(false);
  let installNotice = $state<{ tone: "info" | "success" | "error"; text: string } | null>(null);
  let installNoticeTimer: ReturnType<typeof setTimeout> | undefined;
  let capturing = $derived(ctrlPressed || recording);
  let cursorRingClass = $derived(tapFlash ? "cursor-ring-active" : capturing ? "cursor-ring-recording" : "cursor-ring");

  // The ring only exists while the screen accepts input; read-only and dump
  // overlays keep the system cursor (cursor-not-allowed) as the indicator.
  $effect(() => {
    if (!controlsEnabled) {
      cursorVisible = false;
      cursorDragging = false;
    }
  });

  interface AppInstallDropEvent {
    deviceId?: string;
    fileName?: string;
    status?: TaskStatus;
    stage?: TaskStage;
    percent?: number;
    error?: string;
  }

  let installFollowGeneration = 0;
  // The backend bounds an install, but polling must not run forever if the
  // server restarts and drops its in-memory tasks.
  const installPollTimeoutMs = 15 * 60 * 1000;

  onDestroy(() => {
    installFollowGeneration++;
  });

  function installProgressNotice(percent: number) {
    // Platforms without byte progress keep percent at 0 for the whole install;
    // only call it pushing once the device upload reports real progress.
    const key = percent > 0 ? "screen.drop.pushingProgress" : "screen.drop.installingProgress";
    setInstallNotice("info", $t(key, { values: { percent } }));
  }

  function taskGone(err: unknown): boolean {
    return (err as { response?: { status?: number } })?.response?.status === 404;
  }

  // The install request returns after the upload; the device keeps working in
  // an async task, so follow it until it reaches a terminal state. A 404 means
  // the server no longer tracks it, which is not an install failure.
  async function followInstallTask(id: string): Promise<Task | null> {
    const generation = ++installFollowGeneration;
    const deadline = Date.now() + installPollTimeoutMs;
    while (generation === installFollowGeneration && Date.now() <= deadline) {
      let task: Task;
      try {
        task = await getTask(id);
      } catch (err) {
        if (taskGone(err)) return null;
        throw err;
      }
      if (generation !== installFollowGeneration) return null;
      if (task.status === "queued") {
        setInstallNotice("info", $t("screen.drop.queued"));
      } else if (task.status === "running") {
        if (task.progress.stage === "finalizing") {
          setInstallNotice("info", $t("screen.drop.finalizing"));
        } else {
          installProgressNotice(task.progress.percent ?? 0);
        }
      } else if (task.status === "succeeded" || task.status === "failed") {
        return task;
      }
      await new Promise((resolve) => setTimeout(resolve, 300));
    }
    return null;
  }

  // The desktop app resolves native paths itself and sends the result back as
  // events; subscribing here keeps the same overlay as the browser drop.
  onMount(() => {
    if (!nativeDrop) return;
    let disposed = false;
    const unsubscribes: Array<() => void> = [];
    void import("@wailsio/runtime").then(({ Events }) => {
      if (disposed) return;
      unsubscribes.push(
        Events.On("app-install-dropped", (event) => {
          const data = event.data as AppInstallDropEvent | undefined;
          if (!data || data.deviceId !== deviceId) return;
          if (data.status === "queued") {
            // A drop that started before the screen switched to dump/readonly
            // must not pop up a spinner now; the final result below is still
            // delivered so an earlier spinner can be cleared.
            if (!canInstallDropped) return;
            setInstallNotice("info", $t("screen.drop.queued"));
          } else if (data.status === "running") {
            if (!canInstallDropped) return;
            if (data.stage === "finalizing") {
              setInstallNotice("info", $t("screen.drop.finalizing"));
            } else {
              installProgressNotice(data.percent ?? 0);
            }
          } else if (data.status === "succeeded") {
            setInstallNotice("success", $t("screen.drop.success", { values: { name: data.fileName || "" } }), true);
          } else if (data.status === "failed") {
            setInstallNotice("error", $t("screen.drop.failed", { values: { error: data.error || "" } }), true);
          }
        }),
      );
    });
    return () => {
      disposed = true;
      for (const unsubscribe of unsubscribes) unsubscribe();
    };
  });
  let statusLabel = $derived(
    status === ConnectionStatus.Connected ? "已连接" : status === ConnectionStatus.Connecting ? "连接中..." : "已断开",
  );
  let statusIconClass = $derived(
    status === ConnectionStatus.Connected
      ? "text-green-500"
      : status === ConnectionStatus.Connecting
        ? "text-amber-500"
        : "text-red-500",
  );

  let modeTooltip = $derived(
    mode === ScreenMode.Recording
      ? $t("screen.recording.stop")
      : mode === ScreenMode.Readonly
        ? $t("screen.toolbar.enableTouch")
        : $t("screen.toolbar.toggleTouch"),
  );
  let modeButtonClass = $derived(
    mode === ScreenMode.Recording
      ? "rounded p-0.5 text-red-500 hover:bg-slate-200 dark:hover:bg-slate-700"
      : mode === ScreenMode.Readonly
        ? "rounded p-0.5 bg-blue-500 text-white hover:bg-blue-600"
        : "rounded p-0.5 text-slate-600 dark:text-slate-300 hover:bg-slate-200 dark:hover:bg-slate-700",
  );

  function onModeClick() {
    if (mode === ScreenMode.Recording) {
      setScreenMode(deviceId, ScreenMode.Control);
    } else if (mode === ScreenMode.Control) {
      setScreenMode(deviceId, ScreenMode.Readonly);
    } else {
      setScreenMode(deviceId, ScreenMode.Control);
    }
  }

  let windowWidth = $state(0);
  let windowHeight = $state(0);

  $effect(() => {
    getWindowSize(deviceId)
      .then((size) => {
        if (size?.width && size?.height) {
          windowWidth = Number(size.width);
          windowHeight = Number(size.height);
        }
      })
      .catch(() => {});
  });

  const isLandscape = $derived(screenWidth > screenHeight);
  const displayWidth = $derived(
    isLandscape ? Math.max(windowWidth, windowHeight) : Math.min(windowWidth, windowHeight),
  );
  const displayHeight = $derived(
    isLandscape ? Math.min(windowWidth, windowHeight) : Math.max(windowWidth, windowHeight),
  );

  // Mode management
  let cropDialogOpen = $state(false);
  let encoderDialogOpen = $state(false);
  let clarityDialogOpen = $state(false);
  let screenOn = $state(true);

  // The recorder dies with the screen's connection, so an unmounted screen must
  // not leave a "recording" flag behind for the next mount.
  onDestroy(() => resetScreenRecording(deviceId));

  // scrcpy's #teardown() drops the recorder on every reconnect without the
  // record button being involved; whenever the connection status changes, the
  // remembered flag is re-synced with the recorder's real state.
  $effect(() => {
    void status;
    if (screenRecording[deviceId] && !screenHandler.isRecording?.()) {
      resetScreenRecording(deviceId);
    }
  });

  const PointerEventButtonToAndroidButton = [
    AndroidMotionEventButton.Primary,
    AndroidMotionEventButton.Tertiary,
    AndroidMotionEventButton.Secondary,
    AndroidMotionEventButton.Back,
    AndroidMotionEventButton.Forward,
  ];

  async function inputKeyEvent(keyCode: AndroidKeyCode) {
    await screenHandler.injectKeyCode({
      action: AndroidKeyEventAction.Down,
      keyCode,
      repeat: 0,
      metaState: AndroidKeyEventMeta.None,
    });
    await screenHandler.injectKeyCode({
      action: AndroidKeyEventAction.Up,
      keyCode,
      repeat: 0,
      metaState: AndroidKeyEventMeta.None,
    });
  }

  async function snapshot(): Promise<Blob> {
    let blob: Blob | undefined;

    // Use screenHandler's snapshot method if available (works with WebGL)
    if (screenHandler.snapshot) {
      blob = await screenHandler.snapshot();
    }

    // Fallback to canvas toBlob() if snapshot is not available
    if (!blob && canvasEl) {
      blob = await new Promise<Blob | undefined>((resolve) => {
        canvasEl!.toBlob((blob) => resolve(blob ?? undefined), "image/png");
      });
    }

    if (!blob) {
      throw new Error("Failed to capture screenshot");
    }
    return blob;
  }

  function onMiddleClick() {
    inputKeyEvent(AndroidKeyCode.AndroidHome);
  }

  async function copyScreenshot() {
    const status = await copyScreenshotToClipboard(snapshot);
    if (status === "success") {
      setInstallNotice("success", $t("screen.toolbar.copied"), true);
    } else {
      setInstallNotice("error", $t("screen.toolbar.copyFailed"), true);
    }
  }

  async function dumpHierarchy() {
    try {
      deviceStore.freezeScreen(screenHandler.snapshot);
      await deviceStore.dumpHierarchy();
    } catch (e) {
      console.error("Failed to dump UI hierarchy:", e);
    }
  }

  async function clearHierarchy() {
    deviceStore.dumpImage = null;
    deviceStore.node = null;
    deviceStore.nodeSelected = null;
    console.log("Cleared UI hierarchy cache and overlay.");
  }

  function toggleDumpMode() {
    if (deviceStore.dumping) return;
    if (deviceStore.node) {
      clearHierarchy();
    } else {
      dumpHierarchy();
    }
  }

  function isFileDrag(dataTransfer: DataTransfer | null): boolean {
    return !!dataTransfer && Array.from(dataTransfer.types).includes("Files");
  }

  function isPackageFile(name: string): boolean {
    return name.toLowerCase().endsWith(packageExtension);
  }

  function installErrorMessage(err: unknown): string {
    const message = (err as { response?: { data?: { message?: string } } })?.response?.data?.message;
    if (message) return message;
    return err instanceof Error ? err.message : String(err);
  }

  function setInstallNotice(tone: "info" | "success" | "error", text: string, autoClear = false) {
    if (installNoticeTimer) clearTimeout(installNoticeTimer);
    installNoticeTimer = undefined;
    installNotice = { tone, text };
    if (autoClear) {
      installNoticeTimer = setTimeout(() => {
        installNotice = null;
        installNoticeTimer = undefined;
      }, 5000);
    }
  }

  async function installDroppedFile(file: File) {
    if (!canInstallDropped || installNotice?.tone === "info") return;
    setInstallNotice("info", $t("screen.drop.installing", { values: { name: file.name } }));
    try {
      const task = await installDeviceApp(deviceId, file, (percent) => {
        installProgressNotice(percent);
      });
      const final = await followInstallTask(task.id);
      if (!final) {
        setInstallNotice("info", $t("screen.drop.untracked"));
        return;
      }
      if (final.status === "failed") {
        setInstallNotice("error", $t("screen.drop.failed", { values: { error: final.error || "" } }), true);
      } else {
        setInstallNotice("success", $t("screen.drop.success", { values: { name: file.name } }), true);
      }
    } catch (err) {
      setInstallNotice("error", $t("screen.drop.failed", { values: { error: installErrorMessage(err) } }), true);
    }
  }

  function handleDragEnter(e: DragEvent) {
    if (!isFileDrag(e.dataTransfer)) return;
    // A dropped file must never navigate the SPA away, even when this screen
    // cannot install it (readonly, dump or demo). The Wails runtime already
    // blocks that itself and needs the event to keep bubbling for native drops,
    // so only the web build stops the browser default here.
    if (!nativeDrop) {
      e.preventDefault();
      e.stopPropagation();
    }
    if (!browserDrop) return;
    dropActive = true;
  }

  function handleDragOver(e: DragEvent) {
    if (!isFileDrag(e.dataTransfer)) return;
    if (!nativeDrop) {
      e.preventDefault();
      e.stopPropagation();
    }
    if (!browserDrop) {
      if (e.dataTransfer) {
        e.dataTransfer.dropEffect = "none";
      }
      dropActive = false;
      return;
    }
    if (e.dataTransfer) {
      e.dataTransfer.dropEffect = "copy";
    }
    dropActive = true;
  }

  function handleDragLeave(e: DragEvent) {
    const current = e.currentTarget as HTMLElement;
    const next = e.relatedTarget;
    if (next instanceof Node && current.contains(next)) return;
    dropActive = false;
  }

  async function handleDrop(e: DragEvent) {
    if (!isFileDrag(e.dataTransfer)) return;
    if (!nativeDrop) {
      e.preventDefault();
      e.stopPropagation();
    }
    dropActive = false;
    if (!browserDrop) return;
    const files = Array.from(e.dataTransfer?.files ?? []);
    const file = files.find((candidate) => isPackageFile(candidate.name));
    if (!file) {
      setInstallNotice("error", $t("screen.drop.invalid", { values: { ext: packageExtension } }), true);
      return;
    }
    await installDroppedFile(file);
  }

  function updateCursor(e: PointerEvent, rect: DOMRect) {
    // Touch never shows a ring: the contact point is its own indicator and the
    // system cursor is not over the screen anyway.
    if (!controlsEnabled || (e.pointerType !== "mouse" && e.pointerType !== "pen")) {
      cursorVisible = false;
      cursorDragging = false;
      return;
    }

    if (e.type === "pointerdown") {
      cursorDragging = true;
    } else if (e.type === "pointerup" || e.type === "pointercancel") {
      cursorDragging = false;
    }

    const x = e.clientX - rect.left;
    const y = e.clientY - rect.top;
    const inside = x >= 0 && x <= rect.width && y >= 0 && y <= rect.height;
    // While a button is held the ring stays visible even outside the screen:
    // the axis that left the screen is clamped to its edge while the other
    // axis keeps following the pointer.
    if (inside || cursorDragging) {
      cursorX = clamp(e.clientX, rect.left, rect.right);
      cursorY = clamp(e.clientY, rect.top, rect.bottom);
      cursorVisible = true;
    } else {
      cursorVisible = false;
    }
  }

  // lostpointercapture is the fallback for a pointerup the canvas never sees
  // (window unfocused mid-drag). After a normal pointerup the drag flag is
  // already cleared, so this is a no-op.
  function handleLostPointerCapture(e: PointerEvent) {
    if (!cursorDragging && !touchPressed) return;
    cursorDragging = false;
    cursorVisible = false;
    // The finger may still be pressed when the capture drops (window blur,
    // another element stealing the pointer). End the gesture with Cancel so
    // streaming handlers release it instead of leaving it pressed; pointerup
    // and pointercancel already cleared touchPressed so this never double-fires.
    if (!touchPressed) return;
    touchPressed = false;
    screenHandler.injectTouch({
      action: AndroidMotionEventAction.Cancel,
      pointerId: BigInt(e.pointerId),
      pointerX: lastTouchX,
      pointerY: lastTouchY,
      videoWidth: screenWidth,
      videoHeight: screenHeight,
      pressure: 0,
      actionButton: PointerEventButtonToAndroidButton[0],
      buttons: 0,
    });
  }

  function handlePointer(e: PointerEvent) {
    // The right button belongs to the context menu. Cancelling its pointerdown
    // would also suppress the compatibility contextmenu event the menu needs,
    // so let it bubble untouched instead of injecting it into the device.
    if (e.button === 2) {
      return;
    }

    if (e.type === "pointerdown") {
      // A lost pointerup can leave the flag set; every new gesture starts clean.
      dismissPointer = false;
      if (menuOpen && e.button === 0) {
        // Close the menu on a plain click on the screen, but keep that click
        // out of the device: bits-ui closes the layer from the same pointerdown
        // as long as we do not stop its propagation.
        dismissPointer = true;
        menuOpen = false;
        return;
      }
    } else if (dismissPointer) {
      // Swallow the rest of the dismissing gesture so no Up/Hover reaches the
      // device without the matching Down.
      if (e.type === "pointerup" || e.type === "pointercancel" || e.type === "pointerleave") {
        dismissPointer = false;
      }
      return;
    }

    e.preventDefault();
    e.stopPropagation();

    // Re-sync the Ctrl state from the physical modifier on every pointer event.
    // A keydown can be missed when Ctrl is pressed while the window is unfocused
    // (e.g. after clicking another app), which would otherwise leave the cursor
    // stuck without the Ctrl indicator.
    ctrlPressed = e.ctrlKey;

    const target = e.currentTarget as HTMLElement;
    const rect = target.getBoundingClientRect();

    const { type, clientX, clientY, button, buttons } = e;
    // screenWidth/screenHeight are the streamed video dimensions (device
    // resolution, or the cropped size when crop is enabled). pointerX/pointerY
    // are therefore in that video coordinate space, not in canvas CSS pixels;
    // this is the same space injectTouch expects. The canvas can be centered
    // inside the pane, so the offset comes from its bounding rect.
    const point = relativePoint(clientX, clientY, rect);
    const percentageX = point.x;
    const percentageY = point.y;
    const pointerX = percentageX * screenWidth;
    const pointerY = percentageY * screenHeight;

    updateCursor(e, rect);

    if (type === "pointerleave") {
      hoverStore.visible = false;
      return;
    }

    if (type === "pointermove" || type === "pointerdown") {
      if (displayWidth && displayHeight) {
        hoverStore.x = percentageX * displayWidth;
        hoverStore.y = percentageY * displayHeight;
        hoverStore.percentX = percentageX;
        hoverStore.percentY = percentageY;
        hoverStore.visible = true;
      } else {
        hoverStore.visible = false;
      }
    }

    if (!controlsEnabled) {
      return;
    }

    // Capture before the recording branch too: the ring must keep receiving
    // pointermove events while the mouse is dragged outside the screen,
    // regardless of the mode the screen is in.
    target.setPointerCapture(e.pointerId);

    if (e.ctrlKey || recording) {
      // Only a left-button pointerdown starts a recording tap; other pointer
      // events and buttons are swallowed so they never reach the device.
      if (type === "pointerdown" && button === 0) {
        // Prevent the browser's Ctrl+click context menu / text selection.
        e.preventDefault();
        // x/y are in the video coordinate space matching screenWidth/screenHeight,
        // so the backend scales them by device/video ratio (a no-op when the
        // video size equals the device resolution).
        emitScreenTap({
          deviceId,
          x: pointerX,
          y: pointerY,
          screenWidth,
          screenHeight,
          timestamp: Date.now(),
        });
        tapFlash = true;
        if (tapFlashTimer) clearTimeout(tapFlashTimer);
        tapFlashTimer = setTimeout(() => (tapFlash = false), 150);
      }
      return;
    }

    if (button === 1) {
      if (type === "pointerdown") {
        onMiddleClick(); // Middle button
      }
      return;
    }
    let action: AndroidMotionEventAction;
    switch (type) {
      case "pointerdown":
        action = AndroidMotionEventAction.Down;
        pasteInput?.focus();
        break;
      case "pointermove":
        if (buttons === 0) {
          action = AndroidMotionEventAction.HoverMove;
        } else {
          action = AndroidMotionEventAction.Move;
        }
        break;
      case "pointerup":
        action = AndroidMotionEventAction.Up;
        break;
      case "pointercancel":
        // A cancelled drag (context menu, OS gesture, touch-action scroll)
        // must still end the device gesture it pressed down, or the guest
        // keeps its finger pressed; without a matching Down there is nothing
        // to end.
        if (!touchPressed) return;
        action = AndroidMotionEventAction.Cancel;
        break;
      default:
        throw new Error(`Unsupported event type: ${type}`);
    }

    if (action === AndroidMotionEventAction.Down) {
      touchPressed = true;
    } else if (action === AndroidMotionEventAction.Up || action === AndroidMotionEventAction.Cancel) {
      touchPressed = false;
    }
    lastTouchX = pointerX;
    lastTouchY = pointerY;

    screenHandler.injectTouch({
      action,
      pointerId: BigInt(e.pointerId),
      pointerX,
      pointerY,
      videoWidth: screenWidth,
      videoHeight: screenHeight,
      pressure: buttons === 0 ? 0 : 1,
      actionButton: PointerEventButtonToAndroidButton[button],
      buttons,
    });
  }

  function handleWheel(e: WheelEvent) {
    if (!controlsEnabled || !screenHandler.injectScroll) {
      return;
    }
    if (capturing) {
      return;
    }
    e.preventDefault();

    const target = e.currentTarget as HTMLElement;
    const rect = target.getBoundingClientRect();
    const { x: pointerX, y: pointerY } = videoPoint(e.clientX, e.clientY, rect, screenWidth, screenHeight);

    // Browser wheel deltas are in pixels (typically 100 per notch), lines or
    // pages depending on deltaMode. scrcpy expects scroll amounts in ticks.
    function toTicks(delta: number): number {
      switch (e.deltaMode) {
        case WheelEvent.DOM_DELTA_LINE:
          return delta;
        case WheelEvent.DOM_DELTA_PAGE:
          return delta * 3;
        default:
          return delta / 100;
      }
    }

    // Positive values scroll left/up, negative values scroll right/down, while
    // the browser reports positive deltas when scrolling right/down.
    void screenHandler.injectScroll({
      pointerX,
      pointerY,
      videoWidth: screenWidth,
      videoHeight: screenHeight,
      scrollX: -toTicks(e.deltaX),
      scrollY: -toTicks(e.deltaY),
      buttons: e.buttons,
    });
  }

  // Numeric keypad keys report Numpad* codes, which map to Android
  // KEYCODE_NUMPAD_* and are not handled by every app (and not mapped at all
  // for HarmonyOS/iOS). Normalize them to their main-keyboard equivalents so
  // typing digits on the numpad behaves like typing them normally.
  // Symbols are mapped to their physical-keyboard equivalents because
  // KEYCODE_PLUS/KEYCODE_STAR do not produce characters in most input fields
  // (and STAR is not mapped at all for HarmonyOS/iOS).
  const numpadKeyCodes: Record<string, { keyCode: AndroidKeyCode; extraMetaState?: AndroidKeyEventMeta }> = {
    Numpad0: { keyCode: AndroidKeyCode.Digit0 },
    Numpad1: { keyCode: AndroidKeyCode.Digit1 },
    Numpad2: { keyCode: AndroidKeyCode.Digit2 },
    Numpad3: { keyCode: AndroidKeyCode.Digit3 },
    Numpad4: { keyCode: AndroidKeyCode.Digit4 },
    Numpad5: { keyCode: AndroidKeyCode.Digit5 },
    Numpad6: { keyCode: AndroidKeyCode.Digit6 },
    Numpad7: { keyCode: AndroidKeyCode.Digit7 },
    Numpad8: { keyCode: AndroidKeyCode.Digit8 },
    Numpad9: { keyCode: AndroidKeyCode.Digit9 },
    NumpadAdd: { keyCode: AndroidKeyCode.Equal, extraMetaState: AndroidKeyEventMeta.Shift },
    NumpadSubtract: { keyCode: AndroidKeyCode.Minus },
    NumpadMultiply: { keyCode: AndroidKeyCode.Digit8, extraMetaState: AndroidKeyEventMeta.Shift },
    NumpadDivide: { keyCode: AndroidKeyCode.Slash },
    NumpadDecimal: { keyCode: AndroidKeyCode.Period },
    NumpadComma: { keyCode: AndroidKeyCode.Comma },
    NumpadEnter: { keyCode: AndroidKeyCode.Enter },
    NumpadEqual: { keyCode: AndroidKeyCode.Equal },
  };

  function getMetaState(e: KeyboardEvent): AndroidKeyEventMeta {
    let meta = AndroidKeyEventMeta.None;
    if (e.shiftKey) {
      meta |= AndroidKeyEventMeta.Shift;
    }
    if (e.ctrlKey) {
      meta |= AndroidKeyEventMeta.Ctrl;
    }
    if (e.altKey) {
      meta |= AndroidKeyEventMeta.Alt;
    }
    return meta as AndroidKeyEventMeta;
  }

  function handlePaste(event: ClipboardEvent) {
    if (!controlsEnabled || !screenHandler.pasteClipboard) {
      return;
    }
    event.preventDefault();
    const text = event.clipboardData?.getData("text/plain") ?? "";
    screenHandler.pasteClipboard(text);
    if (pasteInput) {
      pasteInput.value = "";
    }
  }

  // Forward text committed by the host input method (e.g. typing Chinese with
  // an IME). Browsers deliver the committed text via compositionend without a
  // trailing non-composing input event, so it must be handled here. The input
  // value is cleared so a following input event does not send it twice.
  function handleCompositionEnd(event: CompositionEvent) {
    if (!controlsEnabled || !screenHandler.pasteClipboard) {
      return;
    }
    const input = event.currentTarget as HTMLInputElement;
    const text = input.value;
    if (!text) {
      return;
    }
    screenHandler.pasteClipboard(text);
    input.value = "";
  }

  // Forward text inserted without composition (e.g. emoji picker, autofill).
  function handleInput(event: Event) {
    if (!controlsEnabled || !screenHandler.pasteClipboard) {
      return;
    }
    if ((event as InputEvent).isComposing) {
      return;
    }
    const input = event.currentTarget as HTMLInputElement;
    const text = input.value;
    if (!text) {
      return;
    }
    screenHandler.pasteClipboard(text);
    input.value = "";
  }

  async function toggleFreeze() {
    if (deviceStore.dumpImage) {
      deviceStore.dumpImage = null;
      return;
    }
    await deviceStore.freezeScreen(screenHandler.snapshot);
  }

  function toggleScreenPower() {
    screenOn = !screenOn;
    screenHandler.setScreenPowerMode?.(screenOn);
  }

  function syncCtrl(e: KeyboardEvent) {
    ctrlPressed = e.ctrlKey;
  }

  function clearCtrl() {
    ctrlPressed = false;
  }

  // Losing focus mid-drag can swallow pointerup, which would leave the ring
  // stuck on the screen edge forever.
  function handleWindowBlur() {
    clearCtrl();
    cursorVisible = false;
    cursorDragging = false;
    dismissPointer = false;
  }

  function handleKeyevent(e: KeyboardEvent) {
    if (!controlsEnabled) {
      return;
    }
    // Meta will trigger Huawei phone voice assistant, ignore it
    if (e.key === "Meta") {
      return;
    }

    // Let the host input method compose non-ASCII text (e.g. Chinese); the
    // committed result is forwarded by handleCompositionEnd.
    // keyCode 229 is the legacy value browsers report for key events consumed
    // by an IME (e.g. composing pinyin), used by browsers/webviews that do not
    // set isComposing.
    if (e.isComposing || e.keyCode === 229) {
      return;
    }

    // Handle paste shortcuts (Ctrl+V or Cmd+V): skip key injection and let the
    // native paste event fire so the hidden input's onpaste can pick it up.
    if ((e.ctrlKey || e.metaKey) && e.key === "v") {
      return;
    }

    e.preventDefault();

    let keyCode: AndroidKeyCode;
    let extraMetaState: AndroidKeyEventMeta = AndroidKeyEventMeta.None;
    if (e.code in numpadKeyCodes) {
      const mapped = numpadKeyCodes[e.code];
      keyCode = mapped.keyCode;
      extraMetaState = mapped.extraMetaState ?? AndroidKeyEventMeta.None;
    } else if (e.code in AndroidKeyCode) {
      keyCode = AndroidKeyCode[e.code as keyof typeof AndroidKeyCode];
    } else {
      console.log("Unhandled key:", e.key, e.code);
      return;
    }
    const action = e.type === "keydown" ? AndroidKeyEventAction.Down : AndroidKeyEventAction.Up;
    let metaState = (getMetaState(e) | extraMetaState) as AndroidKeyEventMeta;
    screenHandler.injectKeyCode({
      action,
      keyCode,
      repeat: 0,
      metaState,
    });
  }
</script>

<svelte:window onkeydown={syncCtrl} onkeyup={syncCtrl} onblur={handleWindowBlur} />

{#snippet toolbarKeyButtons()}
  {#each keyButtons as { keyCode, tooltip, icon: Icon } (keyCode)}
    <ButtonTooltip
      side="right"
      variant="ghost"
      size="sm"
      disabled={!controlsEnabled || !supportedKeys.includes(keyCode)}
      {tooltip}
      aria-label={tooltip}
      onclick={() => inputKeyEvent(keyCode)}
      class={[toolbarButtonClass, "shrink-0 rounded p-0 disabled:cursor-not-allowed disabled:!pointer-events-auto"]}>
      <Icon />
    </ButtonTooltip>
  {/each}
{/snippet}

{#snippet toolbarTools()}
  {#if screenHandler.rotateDevice}
    <ButtonTooltip
      side="right"
      variant="ghost"
      size="sm"
      disabled={!controlsEnabled}
      tooltip={$t("screen.toolbar.rotate")}
      aria-label={$t("screen.toolbar.rotate")}
      onclick={() => screenHandler.rotateDevice?.()}
      class={[toolbarButtonClass, "shrink-0 rounded p-0 disabled:cursor-not-allowed disabled:!pointer-events-auto"]}>
      <RotatePhone />
    </ButtonTooltip>
  {/if}
  {#if clarityPicker}
    <ButtonTooltip
      side="right"
      variant="ghost"
      size="sm"
      tooltip={$t("screen.toolbar.clarity")}
      aria-label={$t("screen.toolbar.clarity")}
      class={[toolbarButtonClass, "shrink-0 rounded p-0", videoClarity !== DEFAULT_VIDEO_CLARITY && "text-green-500"]}
      onclick={() => (clarityDialogOpen = true)}>
      <span class="text-[10px] font-bold leading-none tracking-tight">{clarityBadge(videoClarity)}</span>
    </ButtonTooltip>
  {/if}
  {#if encoderPicker}
    <ButtonTooltip
      side="right"
      variant="ghost"
      size="sm"
      tooltip={$t("screen.toolbar.encoder")}
      aria-label={$t("screen.toolbar.encoder")}
      class={[toolbarButtonClass, "shrink-0 rounded p-0", videoEncoder && "text-green-500"]}
      onclick={() => (encoderDialogOpen = true)}>
      <Cpu />
    </ButtonTooltip>
  {/if}
  <ButtonTooltip
    side="right"
    variant="ghost"
    size="sm"
    tooltip={$t("screen.toolbar.crop")}
    aria-label={$t("screen.toolbar.crop")}
    class={[toolbarButtonClass, "shrink-0 rounded p-0", cropValue && "text-green-500"]}
    onclick={() => (cropDialogOpen = true)}>
    <Crop />
  </ButtonTooltip>
  <Separator orientation="horizontal" class="my-1 w-6 shrink-0 bg-slate-300 dark:bg-slate-600" />
  <ButtonTooltip
    side="right"
    variant="ghost"
    size="sm"
    disabled={deviceStore.dumping}
    tooltip={$t("screen.toolbar.dump")}
    aria-label={$t("screen.toolbar.dump")}
    class={[toolbarButtonClass, "shrink-0 rounded p-0", deviceStore.node && "text-green-500"]}
    onclick={dumpHierarchy}>
    {#if deviceStore.dumping}
      <Spinner />
    {:else}
      <ListTree />
    {/if}
  </ButtonTooltip>
  <ButtonTooltip
    side="right"
    variant="ghost"
    size="sm"
    tooltip={$t("screen.toolbar.clearHierarchy")}
    aria-label={$t("screen.toolbar.clearHierarchy")}
    class={[toolbarButtonClass, "shrink-0 rounded p-0"]}
    onclick={clearHierarchy}>
    <BrushCleaning />
  </ButtonTooltip>
  <Separator orientation="horizontal" class="my-1 w-6 shrink-0 bg-slate-300 dark:bg-slate-600" />
  <ButtonCopyScreenshot {snapshot} compact={toolbarTwoColumns} />
  <ButtonRecord {screenHandler} {deviceId} compact={toolbarTwoColumns} />
{/snippet}

{#snippet toolbar()}
  {#if toolbarTwoColumns}
    <div class="flex min-h-0 shrink-0 items-center gap-1 self-stretch" data-screen-toolbar>
      <div
        class="flex max-h-full w-10 flex-col items-center gap-0.5 self-center overflow-x-hidden overflow-y-auto rounded-md border border-slate-200 bg-slate-100 p-1 dark:border-slate-700 dark:bg-slate-800">
        {@render toolbarKeyButtons()}
      </div>
      <div
        class="flex max-h-full w-10 flex-col items-center gap-0.5 self-center overflow-x-hidden overflow-y-auto rounded-md border border-slate-200 bg-slate-100 p-1 dark:border-slate-700 dark:bg-slate-800">
        {@render toolbarTools()}
      </div>
    </div>
  {:else}
    <div
      class="flex max-h-full w-10 shrink-0 flex-col items-center gap-0.5 self-center overflow-x-hidden overflow-y-auto rounded-md border border-slate-200 bg-slate-100 p-1 dark:border-slate-700 dark:bg-slate-800"
      data-screen-toolbar>
      {@render toolbarKeyButtons()}
      <Separator orientation="horizontal" class="my-1 w-6 shrink-0 bg-slate-300 dark:bg-slate-600" />
      {@render toolbarTools()}
    </div>
  {/if}
{/snippet}

{#snippet canvasWrapper()}
  <!-- WebKit (the macOS desktop webview) lets this flex item fill the available
       width instead of shrinking to the height-constrained video, which leaves a
       wide empty strip around a portrait screen. Pinning the wrapper to the
       video aspect ratio makes it hug the canvas. -->
  <ContextMenu.Root bind:open={menuOpen}>
    <ContextMenu.Trigger>
      {#snippet child({ props })}
        <div
          {...props}
          class="relative flex max-h-full max-w-full min-h-0 min-w-0 items-center justify-center {isPortrait
            ? 'h-full'
            : 'w-full'}"
          class:file-drop-target-active={dropActive}
          role={canInstallDropped ? "group" : undefined}
          data-file-drop-target={canInstallDropped ? "" : undefined}
          data-device-id={canInstallDropped ? deviceId : undefined}
          style:aspect-ratio={screenWidth && screenHeight ? `${screenWidth} / ${screenHeight}` : undefined}
          ondragenter={handleDragEnter}
          ondragover={handleDragOver}
          ondragleave={handleDragLeave}
          ondrop={handleDrop}>
          {#key wsURL}
            <canvas
              class="max-h-full max-w-full object-contain rounded-md ring-1 ring-gray-300 ring-inset transition-opacity dark:ring-slate-700"
              class:opacity-40={status === ConnectionStatus.Disconnected}
              class:ring-red-500={recording}
              class:dark:ring-red-500={recording}
              class:cursor-none={controlsEnabled}
              class:cursor-not-allowed={!controlsEnabled}
              onpointerdown={handlePointer}
              onpointerup={handlePointer}
              onpointermove={handlePointer}
              onpointerleave={handlePointer}
              onpointercancel={handlePointer}
              onlostpointercapture={handleLostPointerCapture}
              onwheel={handleWheel}
              width={screenWidth}
              height={screenHeight}
              bind:this={canvasEl}
              onclick={() => pasteInput?.focus()}
              {@attach canvasSize.observe}
              {@attach screenHandler.mount}></canvas>
            <input
              bind:this={pasteInput}
              class="absolute top-1/2 left-0 w-px h-px -translate-y-1/2 opacity-0 pointer-events-none"
              tabindex="-1"
              aria-label="Screen keyboard input"
              onkeydown={handleKeyevent}
              onkeyup={handleKeyevent}
              oninput={handleInput}
              oncompositionend={handleCompositionEnd}
              onpaste={handlePaste} />
          {/key}
          {#if dropActive && browserDrop}
            <div
              class="pointer-events-none absolute inset-0 z-20 flex flex-col items-center justify-center gap-2 rounded-md border-2 border-dashed border-primary bg-background/80 p-3 text-center backdrop-blur-sm"
              role="status"
              aria-label={$t("screen.drop.hint", { values: { ext: packageExtension } })}>
              <Upload class="size-8 text-primary" />
              <span class="text-sm font-medium text-foreground">
                {$t("screen.drop.hint", { values: { ext: packageExtension } })}
              </span>
            </div>
          {/if}
          {#if installNotice && !dropActive}
            <div
              class="pointer-events-none absolute top-2 left-1/2 z-20 flex max-w-[calc(100%-1rem)] -translate-x-1/2 items-center gap-1.5 rounded-md border bg-background/95 px-2 py-1 text-xs shadow-sm backdrop-blur-sm {installNotice.tone ===
              'success'
                ? 'border-emerald-500/50 text-emerald-600 dark:text-emerald-400'
                : installNotice.tone === 'error'
                  ? 'border-destructive/50 text-destructive'
                  : 'border-border text-foreground'}"
              role={installNotice.tone === "error" ? "alert" : "status"}>
              {#if installNotice.tone === "info"}
                <Spinner class="size-3 shrink-0" />
              {/if}
              <span class="truncate">{installNotice.text}</span>
            </div>
          {/if}
          {#if cursorVisible}
            <div
              class={`pointer-events-none fixed z-10 size-5 -translate-x-1/2 -translate-y-1/2 rounded-full border-2 ${cursorRingClass}`}
              style:left="{cursorX}px"
              style:top="{cursorY}px"
              aria-hidden="true">
            </div>
          {/if}
        </div>
      {/snippet}
    </ContextMenu.Trigger>
    <ScreenContextMenu
      {controlsEnabled}
      {supportedKeys}
      recording={!!screenRecording[deviceId]}
      canCopyScreenshot={!!screenHandler.snapshot || !!canvasEl}
      canRecord={!!screenHandler.startRecord && !!screenHandler.stopRecord}
      canFreeze={!!screenHandler.snapshot}
      frozen={!!deviceStore.dumpImage}
      dumping={deviceStore.dumping}
      inspecting={!!deviceStore.node}
      canRotate={!!screenHandler.rotateDevice}
      onKey={inputKeyEvent}
      onCopyScreenshot={copyScreenshot}
      onToggleRecording={() => toggleScreenRecording(deviceId, screenHandler)}
      onToggleFreeze={toggleFreeze}
      onToggleDump={toggleDumpMode}
      onRotate={() => screenHandler.rotateDevice?.()} />
  </ContextMenu.Root>
  {#if status === ConnectionStatus.Disconnected && !errorMessage}
    <div
      class="pointer-events-none absolute inset-0 flex flex-col items-center justify-center gap-2"
      role="status"
      aria-label={$t("screen.status.disconnected")}>
      <Unlink class="size-10 text-red-500 drop-shadow-md" />
      {#if retrySeconds > 0}
        <span class="rounded bg-black/60 px-2 py-0.5 text-xs text-white">
          {$t("screen.status.reconnectIn", { values: { seconds: retrySeconds } })}
        </span>
      {/if}
      {#if statusDetail}
        <span
          class="max-w-[16rem] rounded bg-black/60 px-2 py-0.5 text-center text-xs leading-snug break-words text-white">
          {statusDetail}
        </span>
      {/if}
    </div>
  {/if}

  {#if errorMessage}
    <div
      class="pointer-events-none absolute inset-0 flex items-center justify-center p-4"
      role="alert"
      aria-label={errorMessage}>
      <div
        class="flex flex-col items-center gap-2 text-center"
        style:width={canvasSize.width ? `${canvasSize.width}px` : undefined}
        style:max-width="100%">
        <Unlink class="size-10 text-red-500 drop-shadow-md" />
        <span class="rounded bg-black/60 px-2 py-0.5 text-xs break-words text-white">{errorMessage}</span>
        {#if encoderPicker}
          <button
            type="button"
            class="pointer-events-auto rounded bg-primary px-3 py-1 text-xs text-primary-foreground hover:bg-primary/90"
            onclick={() => (encoderDialogOpen = true)}>
            {$t("screen.encoderUnsupportedAction")}
          </button>
        {/if}
      </div>
    </div>
  {/if}

  <DumpMode {screenWidth} {screenHeight} canvasWidth={canvasSize.width} canvasHeight={canvasSize.height} />

  <CropDialog
    bind:active={cropDialogOpen}
    {deviceId}
    initialCrop={cropValue}
    onapply={(v) => (cropValue = v)}
    onclear={() => (cropValue = "")} />

  {#if clarityPicker}
    <ClarityDialog
      bind:active={clarityDialogOpen}
      {platform}
      selected={videoClarity}
      onapply={(value) => onVideoClarityChange?.(value)} />
  {/if}

  {#if encoderPicker}
    <EncoderDialog
      bind:active={encoderDialogOpen}
      {deviceId}
      selected={videoEncoder}
      onapply={(value) => onVideoEncoderChange?.(value)} />
  {/if}
{/snippet}
<div
  {@attach blockSize.observe}
  class={`flex flex-col bg-gray-200 dark:bg-slate-900 ${externalClass}`}
  aria-label="scrcpy-phone"
  style={wrapperStyle}
  {...restProps}>
  {#if showHeader}
    <header
      class="relative flex min-w-0 items-center justify-center gap-1 h-8 overflow-hidden border-b border-slate-200 bg-slate-100 text-sm dark:border-slate-700 dark:bg-slate-800">
      {#if deviceName}
        <span class="absolute left-1 truncate max-w-[calc(100%-60px)] pointer-events-none">{deviceName}</span>
      {/if}
      <div class="flex items-center gap-1 justify-center">
        {#if message && status !== ConnectionStatus.Connecting}
          <span class="truncate text-muted-foreground">{message}</span>
        {/if}
        {#if reconnect}
          <Tooltip.Root>
            <Tooltip.Trigger>
              {#snippet child({ props })}
                <button
                  {...props}
                  type="button"
                  aria-label={$t("screen.status.reconnect", { values: { label: statusLabel } })}
                  class="rounded p-0.5 text-slate-600 dark:text-slate-300 hover:bg-slate-200 dark:hover:bg-slate-700"
                  onclick={reconnect}>
                  {#if status === ConnectionStatus.Disconnected}
                    <Unlink class={`size-4 ${statusIconClass}`} />
                  {:else}
                    <Link
                      class={`size-4 ${statusIconClass}${
                        status === ConnectionStatus.Connecting ? " animate-pulse" : ""
                      }`} />
                  {/if}
                </button>
              {/snippet}
            </Tooltip.Trigger>
            <Tooltip.Content side="bottom">
              <p>{statusLabel}（点击重连）</p>
            </Tooltip.Content>
          </Tooltip.Root>
        {/if}
        {#if control}
          <Tooltip.Root>
            <Tooltip.Trigger>
              {#snippet child({ props })}
                <button {...props} type="button" aria-label={modeTooltip} class={modeButtonClass} onclick={onModeClick}>
                  {#if recording}
                    <CircleStop class="size-4 animate-pulse" />
                  {:else if mode === ScreenMode.Readonly}
                    <Eye class="size-4" />
                  {:else}
                    <MousePointer2 class="size-4 text-green-500" />
                  {/if}
                </button>
              {/snippet}
            </Tooltip.Trigger>
            <Tooltip.Content side="bottom">
              <p>{modeTooltip}</p>
            </Tooltip.Content>
          </Tooltip.Root>
        {/if}
        {#if screenHandler.setScreenPowerMode}
          <Tooltip.Root>
            <Tooltip.Trigger>
              {#snippet child({ props })}
                <button
                  {...props}
                  type="button"
                  class="rounded p-0.5 text-slate-600 dark:text-slate-300 hover:bg-slate-200 dark:hover:bg-slate-700"
                  onclick={toggleScreenPower}>
                  {#if screenOn}
                    <Lightbulb class="size-4 text-green-500" />
                  {:else}
                    <LightbulbOff class="size-4 text-gray-400" />
                  {/if}
                </button>
              {/snippet}
            </Tooltip.Trigger>
            <Tooltip.Content side="bottom">
              <p>{screenOn ? $t("screen.toolbar.turnScreenOff") : $t("screen.toolbar.turnScreenOn")}</p>
            </Tooltip.Content>
          </Tooltip.Root>
        {/if}
        <Tooltip.Root>
          <Tooltip.Trigger>
            {#snippet child({ props })}
              <button
                {...props}
                type="button"
                disabled={!screenHandler.snapshot}
                aria-pressed={!!deviceStore.dumpImage}
                class="rounded p-0.5 text-slate-600 dark:text-slate-300 hover:bg-slate-200 dark:hover:bg-slate-700 disabled:pointer-events-none disabled:opacity-50"
                onclick={toggleFreeze}>
                {#if deviceStore.freezing}
                  <Spinner class="size-4" />
                {:else if deviceStore.dumpImage}
                  <Snowflake class="size-4 text-green-500" />
                {:else}
                  <Snowflake class="size-4 text-gray-400" />
                {/if}
              </button>
            {/snippet}
          </Tooltip.Trigger>
          <Tooltip.Content side="bottom">
            <p>{$t("screen.toolbar.freeze")}</p>
          </Tooltip.Content>
        </Tooltip.Root>
        <Tooltip.Root>
          <Tooltip.Trigger>
            {#snippet child({ props })}
              <button
                {...props}
                type="button"
                disabled={deviceStore.dumping}
                aria-pressed={!!deviceStore.node}
                class="rounded p-0.5 text-slate-600 dark:text-slate-300 hover:bg-slate-200 dark:hover:bg-slate-700 disabled:pointer-events-none disabled:opacity-50"
                onclick={toggleDumpMode}>
                {#if deviceStore.dumping}
                  <Spinner class="size-4" />
                {:else if deviceStore.node}
                  <ListTree class="size-4 text-green-500" />
                {:else}
                  <ListTree class="size-4 text-gray-400" />
                {/if}
              </button>
            {/snippet}
          </Tooltip.Trigger>
          <Tooltip.Content side="bottom">
            <p>{deviceStore.node ? $t("screen.toolbar.exitInspect") : $t("screen.toolbar.dump")}</p>
          </Tooltip.Content>
        </Tooltip.Root>
      </div>
    </header>
  {/if}
  <main class="flex min-h-0 flex-1 flex-col items-center justify-center overflow-hidden bg-gray-200 dark:bg-slate-900">
    <!-- The height chain stays definite so WebKit (the macOS desktop webview)
         constrains the canvas the same way Chromium does; with an auto-height
         chain WebKit ignored the video's max-height and left a large empty area
         above and below a portrait screen. -->
    <div class="flex h-full min-h-0 w-full flex-col">
      <div class="relative flex min-h-0 w-full flex-1 items-stretch justify-center gap-1">
        {#if toolbarShown}
          {@render toolbar()}
        {/if}
        <div class="flex min-h-0 min-w-0 items-center justify-center {canvasColumnClass}">
          {@render canvasWrapper()}
        </div>
      </div>
    </div>
  </main>
</div>

<style>
  /* Wails adds this class to the native drop target itself while a file hovers
     over the webview, so the desktop needs no JS listener for the highlight. */
  .file-drop-target-active {
    outline: 2px dashed var(--primary);
    outline-offset: -2px;
    border-radius: 0.375rem;
  }
</style>
