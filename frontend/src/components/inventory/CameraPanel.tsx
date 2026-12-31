import { Camera, CameraOff, Check } from 'lucide-react';
import type { CameraRead } from '@/hooks/useCameraScanner';
import { useCameraReads, CAMERA_HINT } from '@/hooks/useCameraReads';

/**
 * The camera viewfinder and decoding: Camera mode on the Kits screen, on the
 * Scan screen from 768 px up, and the camera button on the Asset form.
 *
 * The panel is only rendered while the camera is wanted; unmounting it is
 * what releases the camera. A read's value replaces the distance hint.
 */

interface CameraPanelProps {
  /** Turns the beep off. The vibration and the highlight stay. */
  muted?: boolean;
  /** Takes each read instead of the barcode bridge; see useCameraReads. */
  onRead?: (read: CameraRead) => boolean;
}

export function CameraPanel({ muted = false, onRead }: CameraPanelProps) {
  const { videoRef, status, mirrored, lastRead, highlighted, failure } = useCameraReads({ muted, onRead });

  return (
    <div
      data-testid="camera-panel"
      data-status={status}
      className="overflow-hidden rounded-lg border border-gray-200 dark:border-gray-700 bg-white dark:bg-gray-800"
    >
      <div hidden={!!failure} className="relative bg-black">
        <video
          ref={videoRef}
          data-testid="camera-viewfinder"
          aria-label="Camera viewfinder"
          muted
          playsInline
          className="block w-full max-h-[50vh] object-cover"
          style={mirrored ? { transform: 'scaleX(-1)' } : undefined}
        />
        {status === 'starting' && (
          <div className="absolute inset-0 flex items-center justify-center text-sm text-white/80">
            Starting camera…
          </div>
        )}
        {highlighted && (
          <div
            data-testid="camera-read-highlight"
            className="pointer-events-none absolute inset-0 ring-8 ring-inset ring-green-500"
          />
        )}
      </div>

      {failure ? (
        <div
          role="alert"
          className="flex items-start gap-3 px-4 py-6 text-gray-600 dark:text-gray-400"
        >
          <CameraOff className="w-6 h-6 flex-shrink-0" aria-hidden="true" />
          <div>
            <p className="font-medium text-gray-900 dark:text-gray-100">{failure.title}</p>
            <p className="text-sm">{failure.detail}</p>
          </div>
        </div>
      ) : (
        <p
          role="status"
          className="flex items-center gap-2 px-4 py-2 text-sm text-gray-600 dark:text-gray-400"
        >
          {lastRead === null ? (
            <>
              <Camera className="w-4 h-4 flex-shrink-0" aria-hidden="true" />
              {CAMERA_HINT}
            </>
          ) : (
            <>
              <Check className="w-4 h-4 flex-shrink-0 text-green-600 dark:text-green-400" aria-hidden="true" />
              <span className="min-w-0 break-all">
                Last read:{' '}
                <span className="font-medium text-gray-900 dark:text-gray-100">{lastRead}</span>
              </span>
            </>
          )}
        </p>
      )}
    </div>
  );
}
