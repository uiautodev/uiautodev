<script lang="ts">
  import {
    AndroidKeyCode,
    AndroidKeyEventAction,
    AndroidMotionEventAction,
    ScrcpyVideoCodecId,
    type ScrcpyInjectKeyCodeControlMessage,
    type ScrcpyInjectScrollControlMessage,
    type ScrcpyInjectTouchControlMessage,
    type ScrcpyMediaStreamPacket,
  } from "@yume-chan/scrcpy";
  import { WebCodecsVideoDecoder } from "@yume-chan/scrcpy-decoder-webcodecs";
  import { TinyH264Decoder, type ScrcpyVideoDecoder } from "@yume-chan/scrcpy-decoder-tinyh264";
  import Screen from "./screen.svelte";
  import { isWebCodecsUsable } from "./webcodecs";
  import { annexBIsKeyframe, avccToAnnexB } from "./myt-avcc";
  import { RotatingCanvasRenderer, clearCanvas, drawRotatedSource, normalizeMytRotation } from "./myt-screen";
  import { rewriteDeviceStreamURL, baseWSURL } from "$lib/api/api";
  import { deviceSessions } from "$lib/stores/device-sessions";
  import {
    ConnectionController,
    ConnectionStatus,
    type ConnectionState,
    type ConnectHandle,
  } from "$lib/hooks/connection";
  import type { ScreenHandler } from "./types";

  let { deviceId, control = $bindable(true), ...restProps } = $props();

  const supportedKeys = [
    AndroidKeyCode.AndroidHome,
    AndroidKeyCode.AndroidBack,
    AndroidKeyCode.AndroidAppSwitch,
    AndroidKeyCode.Power,
    AndroidKeyCode.VolumeUp,
    AndroidKeyCode.VolumeDown,
  ];

  let screenWidth = $state(720);
  let screenHeight = $state(1280);
  let connection = $state<ConnectionState>({
    status: ConnectionStatus.Connecting,
    retrySeconds: 0,
  });
  let streamMessage = $state("");

  const reactiveSessionId = $derived($deviceSessions.byDevice[deviceId]?.sessionId ?? "");
  const framesURL = $derived(rewriteDeviceStreamURL(`${baseWSURL}/stream/devices/${encodeURIComponent(deviceId)}/screen/frames`, deviceId, reactiveSessionId));
  const webCodecs = isWebCodecsUsable();

  let socket: WebSocket | undefined;
  let canvasEl: HTMLCanvasElement | undefined;
  let renderer: RotatingCanvasRenderer | undefined;
  let decoder: ScrcpyVideoDecoder | undefined;
  let tinyDecoder: TinyH264Decoder | undefined;
  let tinyCanvas: HTMLCanvasElement | undefined;
  let lastTinyFrames = -1;
  let writer: WritableStreamDefaultWriter<ScrcpyMediaStreamPacket> | undefined;
  let writeChain: Promise<unknown> = Promise.resolve();
  let generation = 0;
  let rotation = 0;
  let logicalWidth = 720;
  let logicalHeight = 1280;
  let rafId = 0;
  let scrollTimer: ReturnType<typeof setTimeout> | undefined;
  let pendingScroll: {
    x: number;
    y: number;
    deltaX: number;
    deltaY: number;
    screenWidth: number;
    screenHeight: number;
  } | null = null;

  let connectFn: (() => void) | undefined;

  function disposeDecoder() {
    generation++;
    decoder?.dispose();
    decoder = undefined;
    tinyDecoder = undefined;
    tinyCanvas = undefined;
    writer = undefined;
    writeChain = Promise.resolve();
  }

  function handleText(raw: string) {
    let message: Record<string, any>;
    try {
      message = JSON.parse(raw);
    } catch {
      return;
    }
    if (message.type === "error") {
      streamMessage = String(message.message ?? "myt screen error");
      return;
    }
    if (message.type !== "metadata") return;
    try {
      const width = Number(message.width);
      const height = Number(message.height);
      const nextRotation = normalizeMytRotation(Number(message.rotation ?? 0));
      if (!(width > 0) || !(height > 0)) throw new Error("invalid video metadata size");
      const config = avccToAnnexB(String(message.avcC ?? ""));
      rotation = nextRotation;
      logicalWidth = width;
      logicalHeight = height;
      screenWidth = width;
      screenHeight = height;
      streamMessage = "";
      resetDecoder(config, width, height, nextRotation);
    } catch (err) {
      console.error("[myt] invalid metadata:", err);
      streamMessage = err instanceof Error ? err.message : String(err);
    }
  }

  function enqueueWrite(gen: number, write: () => Promise<void> | void) {
    writeChain = writeChain
      .then(() => {
        if (gen !== generation) return;
        return write();
      })
      .catch((err) => {
        if (gen === generation) console.error("[myt] decoder write failed:", err);
      });
  }

  function resetDecoder(config: Uint8Array, width: number, height: number, nextRotation: number) {
    disposeDecoder();
    if (!canvasEl) return;
    clearCanvas(canvasEl);
    const gen = generation;
    if (webCodecs) {
      if (!renderer) renderer = new RotatingCanvasRenderer(canvasEl);
      renderer.setLogicalSize(width, height, nextRotation);
      const webDecoder = new WebCodecsVideoDecoder({
        codec: ScrcpyVideoCodecId.H264,
        renderer,
      });
      decoder = webDecoder;
      const currentWriter = webDecoder.writable.getWriter();
      writer = currentWriter;
      enqueueWrite(gen, () => currentWriter.write({ type: "configuration", data: config }));
    } else {
      const hidden = document.createElement("canvas");
      hidden.width = width;
      hidden.height = height;
      tinyCanvas = hidden;
      const softwareDecoder = new TinyH264Decoder({ canvas: hidden });
      tinyDecoder = softwareDecoder;
      decoder = softwareDecoder;
      lastTinyFrames = -1;
      const currentWriter = softwareDecoder.writable.getWriter();
      writer = currentWriter;
      enqueueWrite(gen, () => currentWriter.write({ type: "configuration", data: config }));
    }
  }

  function handleBinary(buffer: ArrayBuffer) {
    if (!writer) return;
    const gen = generation;
    const currentWriter = writer;
    const data = new Uint8Array(buffer);
    const keyframe = annexBIsKeyframe(data);
    enqueueWrite(gen, () => currentWriter.write({ type: "data", keyframe, data }));
  }

  function tinyLoop() {
    if (tinyDecoder && tinyCanvas && canvasEl) {
      const frames = tinyDecoder.framesRendered;
      if (frames !== lastTinyFrames) {
        lastTinyFrames = frames;
        if (tinyCanvas.width > 0 && tinyCanvas.height > 0) {
          drawRotatedSource(
            canvasEl,
            tinyCanvas,
            tinyCanvas.width,
            tinyCanvas.height,
            rotation,
            logicalWidth,
            logicalHeight,
          );
        }
      }
    }
    rafId = requestAnimationFrame(tinyLoop);
  }

  function mount(canvas: HTMLCanvasElement): () => void {
    canvasEl = canvas;
    logicalWidth = screenWidth;
    logicalHeight = screenHeight;
    if (!webCodecs) rafId = requestAnimationFrame(tinyLoop);

    const controller = new ConnectionController({
      onChange: (state) => (connection = state),
      connect: (onDisconnect) =>
        new Promise<ConnectHandle>((resolve, reject) => {
          const ws = new WebSocket(framesURL);
          ws.binaryType = "arraybuffer";
          let opened = false;
          ws.onopen = () => {
            opened = true;
            socket = ws;
            streamMessage = "";
            resolve({
              dispose: () => {
                if (socket === ws) socket = undefined;
                ws.close();
              },
            });
          };
          ws.onmessage = (event: MessageEvent) => {
            if (typeof event.data === "string") {
              handleText(event.data);
            } else if (event.data instanceof ArrayBuffer) {
              handleBinary(event.data);
            }
          };
          ws.onerror = () => ws.close();
          ws.onclose = () => {
            if (socket === ws) socket = undefined;
            if (opened) onDisconnect();
            else reject(new Error("websocket closed before open"));
          };
        }),
    });
    connectFn = () => controller.reconnect();
    controller.start();

    return () => {
      controller.dispose();
      connectFn = undefined;
      socket = undefined;
      if (rafId) {
        cancelAnimationFrame(rafId);
        rafId = 0;
      }
      if (scrollTimer) {
        clearTimeout(scrollTimer);
        scrollTimer = undefined;
      }
      pendingScroll = null;
      disposeDecoder();
      renderer = undefined;
      canvasEl = undefined;
    };
  }

  function reconnect() {
    connectFn?.();
  }

  function sendControl(message: Record<string, unknown>) {
    if (socket && socket.readyState === WebSocket.OPEN) {
      socket.send(JSON.stringify(message));
    }
  }

  async function sendTouch(message: Omit<import("@yume-chan/scrcpy").ScrcpyInjectTouchControlMessage, "type">) {
    let action: string;
    switch (message.action) {
      case AndroidMotionEventAction.Down:
        action = "down";
        break;
      case AndroidMotionEventAction.Up:
        action = "up";
        break;
      case AndroidMotionEventAction.Move:
        action = "move";
        break;
      case AndroidMotionEventAction.Cancel:
        action = "cancel";
        break;
      default:
        return;
    }
    sendControl({
      type: "touch",
      action,
      x: message.pointerX,
      y: message.pointerY,
      pointerId: Number(message.pointerId ?? 1),
    });
  }

  async function sendKey(message: Omit<import("@yume-chan/scrcpy").ScrcpyInjectKeyCodeControlMessage, "type">) {
    if (message.action !== AndroidKeyEventAction.Down) return;
    sendControl({
      type: "key",
      keyCode: Number(message.keyCode),
      metaState: Number(message.metaState ?? 0),
    });
  }

  function flushScroll() {
    scrollTimer = undefined;
    const pending = pendingScroll;
    pendingScroll = null;
    if (!pending) return;
    if (pending.deltaX === 0 && pending.deltaY === 0) return;
    sendControl({
      type: "scroll",
      x: pending.x,
      y: pending.y,
      deltaX: pending.deltaX,
      deltaY: pending.deltaY,
      screenWidth: pending.screenWidth,
      screenHeight: pending.screenHeight,
    });
  }

  function sendScroll(message: Omit<import("@yume-chan/scrcpy").ScrcpyInjectScrollControlMessage, "type">) {
    if (!pendingScroll) {
      pendingScroll = {
        x: message.pointerX,
        y: message.pointerY,
        deltaX: 0,
        deltaY: 0,
        screenWidth: message.videoWidth,
        screenHeight: message.videoHeight,
      };
    }
    pendingScroll.x = message.pointerX;
    pendingScroll.y = message.pointerY;
    pendingScroll.screenWidth = message.videoWidth;
    pendingScroll.screenHeight = message.videoHeight;
    // One wheel tick is about 100px; keep the sign as finger movement.
    pendingScroll.deltaX += message.scrollX * 100;
    pendingScroll.deltaY += message.scrollY * 100;
    if (!scrollTimer) scrollTimer = setTimeout(flushScroll, 50);
  }

  function pasteClipboard(text: string) {
    if (!text) return;
    sendControl({ type: "text", text });
  }

  async function snapshot(): Promise<Blob | undefined> {
    if (!canvasEl) return undefined;
    return new Promise<Blob | undefined>((resolve) => {
      canvasEl!.toBlob((blob) => resolve(blob ?? undefined), "image/png");
    });
  }

  const screenHandler: ScreenHandler = {
    mount,
    injectTouch: sendTouch,
    injectKeyCode: sendKey,
    injectScroll: sendScroll,
    pasteClipboard,
    snapshot,
  };
</script>

<Screen
  bind:control
  {deviceId}
  platform="myt"
  {screenWidth}
  {screenHeight}
  {screenHandler}
  {supportedKeys}
  status={connection.status}
  retrySeconds={connection.retrySeconds}
  statusDetail={streamMessage}
  {reconnect}
  {...restProps} />
