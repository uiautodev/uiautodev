// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { afterAll, afterEach, expect, test } from "bun:test";
import { BitmapVideoFrameRenderer, WebGLVideoFrameRenderer } from "@yume-chan/scrcpy-decoder-webcodecs";

// scrcpy.ts reaches $lib/api through record.ts, which reads window.location at
// module load. Other test files leave a partial `window`/`document` behind, so
// install a browser-like window before the dynamic import.
const globals = globalThis as { window?: unknown };
const originalWindow = Object.getOwnPropertyDescriptor(globalThis, "window");
Object.defineProperty(globalThis, "window", {
  value: { location: { protocol: "http:", host: "localhost" }, open() {} },
  configurable: true,
});
const { createVideoFrameRenderer, ScrcpyDeviceControlClient } = await import("./scrcpy");

class FakeWebSocket extends EventTarget {
  static OPEN = 1;
  static CLOSED = 3;
  static instances: FakeWebSocket[] = [];

  binaryType = "arraybuffer";
  readyState = 0;
  closeCalls = 0;

  constructor(readonly url: string) {
    super();
    FakeWebSocket.instances.push(this);
  }

  close(): void {
    this.closeCalls += 1;
    this.readyState = FakeWebSocket.CLOSED;
  }

  send(): void {}

  fail(): void {
    this.dispatchEvent(new Event("error"));
  }
}

const originalWebSocket = globalThis.WebSocket;
const originalIsSupported = Object.getOwnPropertyDescriptor(WebGLVideoFrameRenderer, "isSupported")!;

afterEach(() => {
  globalThis.WebSocket = originalWebSocket;
  Object.defineProperty(WebGLVideoFrameRenderer, "isSupported", originalIsSupported);
  FakeWebSocket.instances = [];
});

afterAll(() => {
  if (originalWindow) {
    Object.defineProperty(globalThis, "window", originalWindow);
  } else {
    delete globals.window;
  }
});

function useFakeWebSocket(): void {
  globalThis.WebSocket = FakeWebSocket;
}

// A connect() that fails before returning a handle must close the socket itself,
// otherwise the server keeps the stream and the device's scrcpy process alive
// until the next retry.
test("a failed connect closes its socket", async () => {
  useFakeWebSocket();
  const client = new ScrcpyDeviceControlClient({ node: {} as HTMLCanvasElement, wsURL: "ws://test" });

  const attempt = client.connect();
  const socket = FakeWebSocket.instances[0];
  socket.fail();

  const error = await attempt.catch((e) => e);
  expect(error).toBeDefined();
  expect(socket.closeCalls).toBeGreaterThan(0);
});

// A stale attempt that fails after being superseded may close its own socket,
// but must never close the socket of the attempt that replaced it.
test("a superseded attempt does not close the newer socket", async () => {
  useFakeWebSocket();
  const client = new ScrcpyDeviceControlClient({ node: {} as HTMLCanvasElement, wsURL: "ws://test" });

  const first = client.connect();
  const firstSocket = FakeWebSocket.instances[0];
  const second = client.connect();
  const secondSocket = FakeWebSocket.instances[1];

  firstSocket.fail();
  expect(await first.catch((e) => e)).toBeDefined();
  expect(firstSocket.closeCalls).toBeGreaterThan(0);
  expect(secondSocket.closeCalls).toBe(0);

  secondSocket.fail();
  expect(await second.catch((e) => e)).toBeDefined();
});

function fakeCanvas(getContext: (type: string) => unknown): HTMLCanvasElement {
  return { width: 1, height: 1, getContext } as unknown as HTMLCanvasElement;
}

const fakeBitmapContext = { transferFromImageBitmap: () => {} };

test("WebGL construction failure falls back to the bitmap renderer", () => {
  Object.defineProperty(WebGLVideoFrameRenderer, "isSupported", { configurable: true, value: true });
  const canvas = fakeCanvas((type) => (type === "bitmaprenderer" ? fakeBitmapContext : null));

  expect(createVideoFrameRenderer(canvas)).toBeInstanceOf(BitmapVideoFrameRenderer);
});

// Shader compilation happens after the canvas is locked to WebGL. The bitmap
// context is then unavailable, so falling back would only produce a black
// screen; the original failure must be surfaced instead.
test("a canvas already locked to WebGL is not used for the bitmap fallback", () => {
  Object.defineProperty(WebGLVideoFrameRenderer, "isSupported", { configurable: true, value: true });
  const gl = {
    VERTEX_SHADER: 0x8b31,
    FRAGMENT_SHADER: 0x8b30,
    createShader: () => ({}),
    shaderSource: () => {},
    compileShader: () => {},
    getShaderParameter: () => false,
    getShaderInfoLog: () => "shader compile failed",
  };
  const canvas = fakeCanvas((type) => (type === "bitmaprenderer" ? null : gl));

  expect(() => createVideoFrameRenderer(canvas)).toThrow("shader compile failed");
});
