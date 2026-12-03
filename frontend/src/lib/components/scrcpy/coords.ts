export interface RectLike {
  left: number;
  top: number;
  width: number;
  height: number;
}

// Maps a viewport point onto a 0..1 position inside the element box. The box is
// the element's bounding rect, which equals the drawn video because the canvas
// keeps the video aspect ratio. Points outside the box are clamped to its edge.
export function relativePoint(clientX: number, clientY: number, rect: RectLike): { x: number; y: number } {
  if (rect.width <= 0 || rect.height <= 0) {
    return { x: 0, y: 0 };
  }
  return {
    x: Math.min(Math.max((clientX - rect.left) / rect.width, 0), 1),
    y: Math.min(Math.max((clientY - rect.top) / rect.height, 0), 1),
  };
}

// Converts a viewport point into the video coordinate space that injectTouch
// expects. The element may be centered inside its pane, so the rect offsets are
// always subtracted instead of assuming the video starts at the pane origin.
export function videoPoint(
  clientX: number,
  clientY: number,
  rect: RectLike,
  videoWidth: number,
  videoHeight: number,
): { x: number; y: number } {
  const point = relativePoint(clientX, clientY, rect);
  return { x: point.x * videoWidth, y: point.y * videoHeight };
}
