/**
 * The heights of the phone camera's read sheet, and where it settles after a
 * drag or a tap. Pure, so the rules are tested without a browser.
 */

/** strip: only the header. auto: grows with the reads, up to half the screen. full: almost the whole screen. */
export type SheetMode = 'strip' | 'auto' | 'full';

export const ROW_PX = 65;
/** The one-line "nothing yet" message under the header. */
export const EMPTY_LINE_PX = 70;
/** What stays of the camera above the full sheet. */
export const FULL_GAP_PX = 56;
export const AUTO_CAP_RATIO = 0.5;
/** Faster than this, a release moves the sheet on instead of snapping back. */
export const FLICK_PX_PER_MS = 0.5;
/** A pointer that moves less than this is a tap, not a drag. */
export const TAP_SLOP_PX = 6;

const ORDER: SheetMode[] = ['strip', 'auto', 'full'];

interface SheetSize {
  viewportPx: number;
  /** The handle and header, which the strip shows alone. */
  headerPx: number;
  /** Rows on screen. */
  rowCount: number;
}

export function sheetHeights({ viewportPx, headerPx, rowCount }: SheetSize): Record<SheetMode, number> {
  const strip = headerPx;
  const grown = headerPx + Math.max(EMPTY_LINE_PX, rowCount * ROW_PX);
  const auto = Math.max(strip, Math.min(grown, Math.round(viewportPx * AUTO_CAP_RATIO)));
  const full = Math.max(auto, viewportPx - FULL_GAP_PX);
  return { strip, auto, full };
}

function nearest(heightPx: number, heights: Record<SheetMode, number>): SheetMode {
  return ORDER.reduce((best, mode) =>
    Math.abs(heights[mode] - heightPx) < Math.abs(heights[best] - heightPx) ? mode : best
  );
}

/**
 * Where the sheet settles when a drag ends. velocityPxPerMs is positive when
 * moving up. A flick moves at least one step from where the drag started.
 */
export function snapAfterDrag(
  start: SheetMode,
  heightPx: number,
  velocityPxPerMs: number,
  heights: Record<SheetMode, number>
): SheetMode {
  const near = nearest(heightPx, heights);
  if (Math.abs(velocityPxPerMs) < FLICK_PX_PER_MS) return near;
  const dir = velocityPxPerMs > 0 ? 1 : -1;
  const stepIndex = Math.min(ORDER.length - 1, Math.max(0, ORDER.indexOf(start) + dir));
  const nearIndex = ORDER.indexOf(near);
  return ORDER[dir > 0 ? Math.max(stepIndex, nearIndex) : Math.min(stepIndex, nearIndex)];
}

/** How far back a release looks to measure the drag's speed. */
export const VELOCITY_WINDOW_MS = 100;

/**
 * The pointer's speed when let go, in px/ms, positive moving up. Measured over
 * the last VELOCITY_WINDOW_MS; zero if the pointer had stopped for longer than
 * that, so a drag that ends still never counts as a flick.
 */
export function releaseVelocity(samples: { t: number; y: number }[], now: number, y: number): number {
  const latest = samples[samples.length - 1];
  if (!latest || now - latest.t > VELOCITY_WINDOW_MS) return 0;
  const earlier = samples.filter((s) => s.t < now);
  const ref = earlier.find((s) => now - s.t <= VELOCITY_WINDOW_MS) ?? earlier[earlier.length - 1];
  if (!ref) return 0;
  return (ref.y - y) / (now - ref.t);
}

/** A tap on the handle or the count opens the sheet full; from full, it goes back. */
export function tapTarget(mode: SheetMode): SheetMode {
  return mode === 'full' ? 'auto' : 'full';
}
