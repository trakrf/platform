import { useEffect, useRef, type ReactNode } from 'react';
import { Camera, CameraOff, Check, Volume2, VolumeX, X } from 'lucide-react';
import { useCameraReads, CAMERA_HINT } from '@/hooks/useCameraReads';
import { useUIStore } from '@/stores/uiStore';

interface CameraTakeoverProps {
  muted: boolean;
  onToggleMute: () => void;
  /** The sheet of reads at the bottom. */
  sheet: ReactNode;
}

const CORNER = 'absolute w-8 h-8 border-[3px] transition-colors duration-150';

/**
 * Camera mode on the Scan page on a phone: the camera fills the screen and the
 * reads ride up from the bottom in a sheet.
 *
 * Rendered in the page rather than a portal, and before the page's popups, so
 * it covers the app header but the share, asset and settings popups still open
 * above it. Nothing in it sets a z-index: the parts stack in DOM order, so the
 * sheet's own popups are not trapped under the top bar.
 */
export function CameraTakeover({ muted, onToggleMute, sheet }: CameraTakeoverProps) {
  const { videoRef, status, mirrored, lastRead, highlighted, failure } = useCameraReads({ muted });
  const leaveRef = useRef<HTMLButtonElement>(null);
  const leaveCameraMode = useUIStore((s) => s.leaveCameraMode);

  useEffect(() => {
    leaveRef.current?.focus();
  }, []);

  const corner = highlighted ? 'border-green-500' : 'border-white';
  const topBarButton = 'h-10 w-10 flex items-center justify-center rounded-full bg-black/40 text-white hover:bg-black/60';

  return (
    <div
      // Not aria-modal: the share and settings popups open as siblings after
      // it, and a modal dialog would hide them from screen readers.
      role="dialog"
      aria-label="Camera scan"
      data-testid="camera-takeover"
      className="fixed inset-0 z-50 h-[100dvh] bg-black overflow-hidden"
    >
      <div data-testid="camera-panel" data-status={status} className="absolute inset-0">
        <video
          ref={videoRef}
          data-testid="camera-viewfinder"
          aria-label="Camera viewfinder"
          muted
          playsInline
          hidden={!!failure}
          className="absolute inset-0 h-full w-full object-cover"
          style={mirrored ? { transform: 'scaleX(-1)' } : undefined}
        />
        {status === 'starting' && !failure && (
          <div className="absolute inset-x-0 top-1/4 text-center text-sm text-white/80">Starting camera…</div>
        )}

        {failure ? (
          <div role="alert" className="absolute inset-x-6 top-24 flex items-start gap-3 text-white">
            <CameraOff className="w-6 h-6 flex-shrink-0" aria-hidden="true" />
            <div>
              <p className="font-medium">{failure.title}</p>
              <p className="text-sm text-white/80">{failure.detail}</p>
            </div>
          </div>
        ) : (
          <div className="absolute inset-x-0 top-[14%] flex flex-col items-center gap-4 px-6 pointer-events-none">
            <div
              data-testid="camera-frame"
              data-highlighted={String(highlighted)}
              className={`relative w-64 h-40 max-w-full transition-transform duration-150 drop-shadow-[0_1px_2px_rgba(0,0,0,0.7)] ${highlighted ? 'scale-[0.96]' : ''}`}
            >
              <span className={`${CORNER} ${corner} left-0 top-0 border-r-0 border-b-0 rounded-tl-xl`} />
              <span className={`${CORNER} ${corner} right-0 top-0 border-l-0 border-b-0 rounded-tr-xl`} />
              <span className={`${CORNER} ${corner} left-0 bottom-0 border-r-0 border-t-0 rounded-bl-xl`} />
              <span className={`${CORNER} ${corner} right-0 bottom-0 border-l-0 border-t-0 rounded-br-xl`} />
            </div>
            <p
              role="status"
              className="flex max-w-full items-center gap-2 rounded-full bg-black/60 px-4 py-2 text-sm text-white"
            >
              {lastRead === null ? (
                <>
                  <Camera className="w-4 h-4 flex-shrink-0" aria-hidden="true" />
                  {CAMERA_HINT}
                </>
              ) : (
                <>
                  <Check className="w-4 h-4 flex-shrink-0 text-green-400" aria-hidden="true" />
                  <span className="min-w-0 truncate">
                    Last read: <span className="font-medium">{lastRead}</span>
                  </span>
                </>
              )}
            </p>
          </div>
        )}
      </div>

      {/* The fade keeps the title readable over a bright scene. */}
      <div className="absolute inset-x-0 top-0 flex items-center justify-between px-3 pb-6 pt-[calc(env(safe-area-inset-top)+0.5rem)] bg-gradient-to-b from-black/60 to-transparent">
        <button ref={leaveRef} type="button" aria-label="Leave camera" onClick={leaveCameraMode} className={topBarButton}>
          <X className="w-5 h-5" />
        </button>
        <span className="text-base font-semibold text-white">Camera</span>
        <button
          type="button"
          aria-label={muted ? 'Turn sound on' : 'Mute sound'}
          title={muted ? 'Turn sound on' : 'Mute sound'}
          onClick={onToggleMute}
          className={topBarButton}
        >
          {muted ? <VolumeX className="w-5 h-5" /> : <Volume2 className="w-5 h-5" />}
        </button>
      </div>

      {sheet}
    </div>
  );
}
