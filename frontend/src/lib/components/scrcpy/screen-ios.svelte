<script lang="ts">
  import { flushSync } from "svelte";
  import { api, baseWSURL, getScreenshot, pressKey, inputText } from "$lib/api/api";
  import {
    ConnectionController,
    ConnectionStatus,
    type ConnectionState,
    type ConnectHandle,
  } from "$lib/hooks/connection";
  import Screen from "./screen.svelte";
  import { getKeyName } from "./keymap";
  import type { ScreenHandler } from "./types";
  import { isWebCodecsUsable } from "./webcodecs";
  import {
    AndroidKeyCode,
    AndroidKeyEventAction,
    AndroidKeyEventMeta,
    AndroidMotionEventAction,
    type ScrcpyInjectTouchControlMessage,
    type ScrcpyInjectKeyCodeControlMessage,
  } from "@yume-chan/scrcpy";

  let { deviceId, streamTouch = false, ...restProps } = $props();

  let screenWidth = $state(200);
  let screenHeight = $state(400);
  let connection = $state<ConnectionState>({
    status: ConnectionStatus.Connecting,
    retrySeconds: 0,
  });

  const framesURL = `${baseWSURL}/stream/devices/${deviceId}/screen/frames`;

  function decodeBase64(value: string): Uint8Array {
    return Uint8Array.from(atob(value), (c) => c.charCodeAt(0));
  }

  function h264CodecString(avcC: Uint8Array): string {
    const hex = (n: number) => n.toString(16).padStart(2, "0");
    return avcC.length < 4 ? "avc1.42E01E" : `avc1.${hex(avcC[1])}${hex(avcC[2])}${hex(avcC[3])}`;
  }

  // Control commands are sent over the same websocket that carries screen
  // frames, matching the harmony live view. Only vphone backends handle them.
  let controlSocket: WebSocket | undefined;
  // Whether the live-touch gesture currently pressed on the guest sent its
  // down over the open socket. A dropped down makes later moves/ups no-ops
  // until a new down succeeds, and a dropped up leaves nothing to replay on a
  // reconnected socket whose backend session already released the touch.
  let touchSent = false;

  function sendControl(message: Record<string, unknown>): boolean {
    if (controlSocket && controlSocket.readyState === WebSocket.OPEN) {
      try {
        controlSocket.send(JSON.stringify(message));
        return true;
      } catch (err) {
        console.error("[iOS] Control send failed:", err);
        controlSocket.close();
        return false;
      }
    }
    return false;
  }

  async function snapshot(): Promise<Blob | undefined> {
    try {
      return await getScreenshot(deviceId);
    } catch (err) {
      console.error("[iOS] Screenshot failed:", err);
      return undefined;
    }
  }

  // Swipe gesture state tracking
  let swipeStartX = $state(0);
  let swipeStartY = $state(0);
  let swipeStartTime = $state(0);
  let isSwiping = $state(false);

  async function tapAction(x: number, y: number) {
    try {
      await api.post(`/api/v1/devices/${deviceId}/actions/tap`, { x, y, screenWidth, screenHeight });
    } catch (err) {
      console.error("[iOS] Tap failed:", err);
    }
  }

  async function swipeAction(x1: number, y1: number, x2: number, y2: number, durationMs: number) {
    try {
      await api.post(`/api/v1/devices/${deviceId}/actions/swipe`, {
        x1,
        y1,
        x2,
        y2,
        durationMs,
        screenWidth,
        screenHeight,
      });
    } catch (err) {
      console.error("[iOS] Swipe failed:", err);
    }
  }

  let connectFn: (() => void) | undefined;

  function mount(canvas: HTMLCanvasElement): () => void {
    const ctx = canvas.getContext("2d");
    let videoDecoder: VideoDecoder | undefined;
    let frameTimestamp = 0;
    let forceJpeg = false;

    function closeVideoDecoder() {
      try {
        videoDecoder?.close();
      } catch {
        // The decoder is already closed after an error.
      }
      videoDecoder = undefined;
      frameTimestamp = 0;
    }

    function drawVideoFrame(frame: VideoFrame) {
      try {
        const width = frame.displayWidth;
        const height = frame.displayHeight;
        if (canvas.width !== width || canvas.height !== height) {
          screenWidth = width;
          screenHeight = height;
          // Apply the bound canvas dimensions synchronously; deferring to
          // requestAnimationFrame stalls when the tab is backgrounded and
          // keeps the decoder frame open.
          flushSync();
        }
        ctx?.drawImage(frame, 0, 0);
      } finally {
        frame.close();
      }
    }

    const controller = new ConnectionController({
      onChange: (state) => (connection = state),
      connect: (onDisconnect) =>
        new Promise<ConnectHandle>((resolve, reject) => {
          const codec = forceJpeg || !isWebCodecsUsable() ? "jpeg" : "h264";
          const socket = new WebSocket(`${framesURL}?codec=${codec}`);
          socket.binaryType = "arraybuffer";
          let opened = false;

          const fallbackToJpeg = (message: string, err: unknown) => {
            console.error(message, err);
            forceJpeg = true;
            socket.close();
          };
          socket.onopen = () => {
            opened = true;
            controlSocket = socket;
            touchSent = false;
            resolve({ dispose: () => socket.close() });
          };
          socket.onmessage = async (event: MessageEvent) => {
            if (typeof event.data === "string") {
              let config: { type?: string; codec?: string; width?: number; height?: number; description?: string };
              try {
                config = JSON.parse(event.data);
              } catch {
                return;
              }
              if (config.type !== "video" || config.codec !== "h264" || !config.description) return;
              try {
                const description = decodeBase64(config.description);
                closeVideoDecoder();
                videoDecoder = new VideoDecoder({
                  output: drawVideoFrame,
                  error: (err) => fallbackToJpeg("[iOS] Video decode error:", err),
                });
                if (config.width && config.height) {
                  screenWidth = config.width;
                  screenHeight = config.height;
                }
                videoDecoder.configure({
                  codec: h264CodecString(description),
                  description,
                  optimizeForLatency: true,
                });
              } catch (err) {
                fallbackToJpeg("[iOS] Video configure error:", err);
              }
              return;
            }
            if (!(event.data instanceof ArrayBuffer)) return;
            if (videoDecoder) {
              if (videoDecoder.state !== "configured") return;
              try {
                const bytes = new Uint8Array(event.data);
                if (bytes.length < 2) return;
                videoDecoder.decode(
                  new EncodedVideoChunk({
                    type: (bytes[0] & 1) !== 0 ? "key" : "delta",
                    timestamp: frameTimestamp++ * 1000,
                    data: bytes.subarray(1),
                  }),
                );
              } catch (err) {
                fallbackToJpeg("[iOS] Video decode submit error:", err);
              }
              return;
            }
            try {
              const blob = new Blob([event.data], { type: "image/jpeg" });
              const bitmap = await createImageBitmap(blob);
              if (canvas.width !== bitmap.width || canvas.height !== bitmap.height) {
                // Update screen dimensions FIRST; the bound canvas width/height
                // attributes are applied on the next frame and reset the bitmap, so
                // draw only after that.
                screenWidth = bitmap.width;
                screenHeight = bitmap.height;
                await new Promise((resolve) => requestAnimationFrame(resolve));
              }
              ctx?.drawImage(bitmap, 0, 0);
              bitmap.close();
            } catch (err) {
              console.error("[iOS] Frame decode error:", err);
            }
          };
          socket.onerror = () => {
            socket.close();
          };
          socket.onclose = () => {
            closeVideoDecoder();
            if (controlSocket === socket) {
              controlSocket = undefined;
              touchSent = false;
            }
            if (opened) onDisconnect();
            else reject(new Error("websocket closed before open"));
          };
        }),
    });

    connectFn = () => controller.reconnect();
    controller.start();

    return () => {
      controller.dispose();
      closeVideoDecoder();
      connectFn = undefined;
      controlSocket = undefined;
      touchSent = false;
    };
  }

  function reconnect() {
    connectFn?.();
  }

  async function injectTouch(message: Omit<ScrcpyInjectTouchControlMessage, "type">) {
    if (streamTouch) {
      let action: "down" | "move" | "up";
      switch (message.action) {
        case AndroidMotionEventAction.Down:
          action = "down";
          break;
        case AndroidMotionEventAction.Move:
          action = "move";
          break;
        case AndroidMotionEventAction.Up:
        // vphoned only knows down/move/up; a cancelled gesture must release
        // the virtual finger it pressed instead of leaving it held.
        case AndroidMotionEventAction.Cancel:
          action = "up";
          break;
        default:
          return;
      }
      // The backend tracks one pressed finger per websocket session: drop
      // moves/ups whose down never went out on this socket, and forget the
      // gesture after an up (or a failed send) so a reconnect cannot replay
      // half a sequence.
      if (action !== "down" && !touchSent) return;
      const sent = sendControl({
        type: "touch",
        action,
        x: message.pointerX,
        y: message.pointerY,
        screenWidth,
        screenHeight,
      });
      if (action === "down") {
        touchSent = sent;
      } else if (action === "up" || !sent) {
        touchSent = false;
      }
      return;
    }
    if (message.action === AndroidMotionEventAction.Cancel) {
      // A cancelled gesture must not replay as a tap or swipe.
      return;
    }
    if (message.action === 0) {
      // ACTION_DOWN: record start position
      isSwiping = false;
      swipeStartX = message.pointerX;
      swipeStartY = message.pointerY;
      swipeStartTime = performance.now();
    } else if (message.action === 2) {
      // ACTION_MOVE: track the latest position
      isSwiping = true;
    } else if (message.action === 1) {
      // ACTION_UP: if moved more than a small threshold, send swipe; otherwise tap
      const dx = message.pointerX - swipeStartX;
      const dy = message.pointerY - swipeStartY;
      const distance = Math.sqrt(dx * dx + dy * dy);
      const durationMs = Math.round(performance.now() - swipeStartTime);
      if (isSwiping || distance > screenWidth * 0.02) {
        await swipeAction(swipeStartX, swipeStartY, message.pointerX, message.pointerY, Math.max(durationMs, 50));
      } else {
        await tapAction(message.pointerX, message.pointerY);
      }
    }
  }

  async function injectKeyCode(message: Omit<ScrcpyInjectKeyCodeControlMessage, "type">) {
    if (message.action !== AndroidKeyEventAction.Down) {
      return;
    }
    const key = getKeyName(message.keyCode);
    if (!key) {
      return;
    }
    try {
      await pressKey(deviceId, key, message.metaState ?? AndroidKeyEventMeta.None);
    } catch (err) {
      console.error("[iOS] PressKey failed:", err);
    }
  }

  function pasteClipboard(text: string) {
    inputText(deviceId, text).catch((err) => {
      console.error("[iOS] InputText failed:", err);
    });
  }

  const screenHandler: ScreenHandler = {
    mount,
    injectTouch,
    injectKeyCode,
    pasteClipboard,
    snapshot,
  };
</script>

<Screen
  {screenHandler}
  {screenWidth}
  {screenHeight}
  {deviceId}
  platform="ios"
  status={connection.status}
  retrySeconds={connection.retrySeconds}
  {reconnect}
  supportedKeys={[AndroidKeyCode.AndroidHome, AndroidKeyCode.VolumeUp, AndroidKeyCode.VolumeDown]}
  {...restProps} />
