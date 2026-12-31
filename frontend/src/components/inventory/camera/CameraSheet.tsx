import { useEffect, useLayoutEffect, useRef, useState, type PointerEvent, type ReactNode } from 'react';
import { releaseVelocity, sheetHeights, snapAfterDrag, tapTarget, TAP_SLOP_PX, type SheetMode } from './sheetGeometry';

/** Spread on the header's count row, so it can be dragged and tapped like the handle. */
export interface SheetDragProps {
  onPointerDown: (e: PointerEvent<HTMLElement>) => void;
  onPointerMove: (e: PointerEvent<HTMLElement>) => void;
  onPointerUp: (e: PointerEvent<HTMLElement>) => void;
  onPointerCancel: () => void;
  className: string;
}

interface CameraSheetProps {
  header: (mode: SheetMode, dragProps: SheetDragProps) => ReactNode;
  children: (mode: SheetMode) => ReactNode;
  /** Rows on screen, for how far the sheet grows on its own. */
  rowCount: number;
}

interface Drag {
  pointerId: number;
  startY: number;
  startHeight: number;
  startMode: SheetMode;
  onHandle: boolean;
  dragging: boolean;
  /** The height the drag has reached, kept here so a release never reads a render behind. */
  height: number;
  samples: { t: number; y: number }[];
}

// Presses on these do their own thing; only the handle among them starts a drag.
const OWN_CONTROLS = 'button, a, input, [role="menu"], [role="menuitem"]';

/**
 * The white sheet of reads over the phone camera. It grows a row per read up
 * to half the screen, and can be dragged or tapped between a strip, that
 * height, and almost full. It animates its height, never a transform: the
 * rows' popups are fixed-position and would be placed against a transformed
 * sheet instead of the screen.
 */
export function CameraSheet({ header, children, rowCount }: CameraSheetProps) {
  const [mode, setMode] = useState<SheetMode>('auto');
  const [viewportPx, setViewportPx] = useState(() => window.innerHeight);
  const [headerPx, setHeaderPx] = useState(0);
  const [liveHeight, setLiveHeight] = useState<number | null>(null);
  const headerRef = useRef<HTMLDivElement>(null);
  const handleRef = useRef<HTMLButtonElement>(null);
  const drag = useRef<Drag | null>(null);
  const skipClick = useRef(false);

  useEffect(() => {
    const onResize = () => setViewportPx(window.innerHeight);
    window.addEventListener('resize', onResize);
    return () => window.removeEventListener('resize', onResize);
  }, []);

  // The strip is exactly the handle and header, whatever they hold right now.
  useLayoutEffect(() => {
    const el = headerRef.current;
    if (!el) return;
    const measure = () => setHeaderPx(el.offsetHeight);
    measure();
    if (typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => observer.disconnect();
  }, []);

  const heights = sheetHeights({ viewportPx, headerPx, rowCount });

  const onPointerDown = (e: PointerEvent<HTMLElement>) => {
    // Only the main button, and one pointer at a time.
    if (e.button !== 0 || drag.current) return;
    skipClick.current = false;
    const target = e.target as HTMLElement;
    const control = target.closest(OWN_CONTROLS);
    if (control && control !== handleRef.current) return;
    drag.current = {
      pointerId: e.pointerId,
      startY: e.clientY ?? 0,
      startHeight: heights[mode],
      startMode: mode,
      onHandle: control === handleRef.current,
      dragging: false,
      height: heights[mode],
      samples: [{ t: e.timeStamp, y: e.clientY ?? 0 }],
    };
  };

  const onPointerMove = (e: PointerEvent<HTMLElement>) => {
    const d = drag.current;
    if (!d || e.pointerId !== d.pointerId) return;
    // A mouse let go outside the page never sent its pointerup.
    if (e.buttons === 0) {
      onPointerCancel();
      return;
    }
    const y = e.clientY ?? 0;
    const up = d.startY - y;
    if (!d.dragging) {
      if (Math.abs(up) < TAP_SLOP_PX) return;
      d.dragging = true;
      e.currentTarget.setPointerCapture?.(e.pointerId);
    }
    d.samples.push({ t: e.timeStamp, y });
    if (d.samples.length > 20) d.samples.shift();
    d.height = Math.min(heights.full, Math.max(heights.strip, d.startHeight + up));
    setLiveHeight(d.height);
  };

  const onPointerUp = (e: PointerEvent<HTMLElement>) => {
    const d = drag.current;
    if (!d || e.pointerId !== d.pointerId) return;
    drag.current = null;
    if (d.dragging) {
      const velocity = releaseVelocity(d.samples, e.timeStamp, e.clientY ?? 0);
      setMode(snapAfterDrag(d.startMode, d.height, velocity, heights));
      setLiveHeight(null);
      if (d.onHandle) {
        // The handle's own click would follow and undo the snap. If no click
        // comes, the next one (or Enter) must still work.
        skipClick.current = true;
        setTimeout(() => { skipClick.current = false; }, 0);
      }
    } else if (!d.onHandle) {
      // The handle's taps come through its click, which keyboards use too.
      setMode(tapTarget(mode));
    }
  };

  const onPointerCancel = () => {
    drag.current = null;
    setLiveHeight(null);
  };

  const dragProps: SheetDragProps = { onPointerDown, onPointerMove, onPointerUp, onPointerCancel, className: 'touch-none' };
  const heightPx = liveHeight ?? heights[mode];
  const expanded = mode === 'full';

  return (
    <div
      data-testid="camera-sheet"
      data-mode={mode}
      style={{ height: `calc(${heightPx}px + env(safe-area-inset-bottom))` }}
      className={`absolute inset-x-0 bottom-0 flex flex-col rounded-t-2xl bg-white dark:bg-gray-800 shadow-[0_-8px_30px_rgba(0,0,0,0.25)] pb-[env(safe-area-inset-bottom)] ${
        liveHeight === null ? 'transition-[height] duration-200 motion-reduce:transition-none' : ''
      }`}
    >
      <div ref={headerRef}>
        <button
          ref={handleRef}
          type="button"
          aria-expanded={expanded}
          aria-label={expanded ? 'Show less of the list' : 'Show more of the list'}
          onClick={() => {
            if (skipClick.current) {
              skipClick.current = false;
              return;
            }
            setMode(tapTarget(mode));
          }}
          {...dragProps}
          className="flex w-full justify-center pt-2 pb-1.5 touch-none"
        >
          <span className="h-1.5 w-10 rounded-full bg-gray-300 dark:bg-gray-600" />
        </button>
        {header(mode, dragProps)}
      </div>
      <div className="flex-1 min-h-0 overflow-y-auto">{children(mode)}</div>
    </div>
  );
}
