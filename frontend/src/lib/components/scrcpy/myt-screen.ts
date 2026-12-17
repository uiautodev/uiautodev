import type { VideoFrameRenderer } from "@yume-chan/scrcpy-decoder-webcodecs";

function normalizeRotation(rotation: number): number {
  const value = ((rotation % 360) + 360) % 360;
  return (Math.round(value / 90) * 90) % 360;
}

function ensureCanvasSize(canvas: HTMLCanvasElement, width: number, height: number): void {
  if (width > 0 && canvas.width !== width) canvas.width = width;
  if (height > 0 && canvas.height !== height) canvas.height = height;
}

export function clearCanvas(canvas: HTMLCanvasElement): void {
  const ctx = canvas.getContext("2d");
  if (!ctx) return;
  ctx.save();
  ctx.fillStyle = "#000";
  ctx.fillRect(0, 0, canvas.width, canvas.height);
  ctx.restore();
}

/** Draw an image/canvas/video frame rotated into a logical display canvas. */
export function drawRotatedSource(
  canvas: HTMLCanvasElement,
  source: CanvasImageSource,
  sourceWidth: number,
  sourceHeight: number,
  rotation: number,
  logicalWidth: number,
  logicalHeight: number,
): void {
  if (sourceWidth <= 0 || sourceHeight <= 0 || logicalWidth <= 0 || logicalHeight <= 0) return;
  ensureCanvasSize(canvas, logicalWidth, logicalHeight);
  const ctx = canvas.getContext("2d");
  if (!ctx) return;
  const rot = normalizeRotation(rotation);
  ctx.save();
  ctx.fillStyle = "#000";
  ctx.fillRect(0, 0, canvas.width, canvas.height);
  switch (rot) {
    case 90:
      ctx.translate(logicalWidth, 0);
      ctx.rotate(Math.PI / 2);
      ctx.drawImage(source, 0, 0, sourceWidth, sourceHeight);
      break;
    case 180:
      ctx.translate(logicalWidth, logicalHeight);
      ctx.rotate(Math.PI);
      ctx.drawImage(source, 0, 0, sourceWidth, sourceHeight);
      break;
    case 270:
      ctx.translate(0, logicalHeight);
      ctx.rotate(-Math.PI / 2);
      ctx.drawImage(source, 0, 0, sourceWidth, sourceHeight);
      break;
    default:
      ctx.drawImage(source, 0, 0, logicalWidth, logicalHeight);
      break;
  }
  ctx.restore();
}

/**
 * VideoFrameRenderer for WebCodecsVideoDecoder that rotates the encoded
 * landscape H.264 frames into the stream's logical display orientation.
 */
export class RotatingCanvasRenderer implements VideoFrameRenderer {
  private rotation = 0;
  private logicalWidth = 0;
  private logicalHeight = 0;
  private frameWidth = 0;
  private frameHeight = 0;

  constructor(private readonly canvas: HTMLCanvasElement) {}

  setLogicalSize(width: number, height: number, rotation: number): void {
    this.logicalWidth = width;
    this.logicalHeight = height;
    this.rotation = normalizeRotation(rotation);
    ensureCanvasSize(this.canvas, width, height);
  }

  // WebCodecsVideoDecoder calls setSize with the SPS encoded dimensions.
  setSize(width: number, height: number): void {
    this.frameWidth = width;
    this.frameHeight = height;
  }

  draw(frame: VideoFrame): void {
    const sourceWidth = frame.displayWidth || this.frameWidth;
    const sourceHeight = frame.displayHeight || this.frameHeight;
    drawRotatedSource(
      this.canvas,
      frame,
      sourceWidth,
      sourceHeight,
      this.rotation,
      this.logicalWidth,
      this.logicalHeight,
    );
  }
}

export function normalizeMytRotation(rotation: number): number {
  return normalizeRotation(rotation);
}
