import { useEffect, useRef, useState } from 'react';
import { Camera, CameraOff, Check } from 'lucide-react';
import { useCameraScanner, type CameraRead, type CameraStatus } from '@/hooks/useCameraScanner';
import { createReadFeedback } from '@/lib/camera/readFeedback';
import { routeBarcodeRead } from '@/lib/device/barcode-bridge';

/**
 * The camera viewfinder and decoding: Camera mode on the Scan and Kits screens,
 * and the camera button on the Asset form.
 *
 * Reads go through routeBarcodeRead, so they land wherever a sled barcode read
 * would, unless onRead takes them. The panel is only rendered while the camera
 * is wanted; unmounting it is what releases the camera.
 *
 * Each new read beeps, vibrates, and flashes the viewfinder, and its value
 * replaces the distance hint: on a phone the read list is below the fold.
 */

const HIGHLIGHT_MS = 400;

const FAILURE_COPY: Partial<Record<CameraStatus, { title: string; detail: string }>> = {
  denied: {
    title: 'Camera access is blocked',
    detail: 'Allow camera access for this site in your browser settings, then turn the camera on again.',
  },
  'no-camera': {
    title: 'No camera found',
    detail: 'This device has no camera we can use. Use a reader or a barcode sled instead.',
  },
  unsupported: {
    title: 'Camera not available in this browser',
    detail: 'Camera scanning needs a current browser and a secure (https) page.',
  },
  error: {
    title: 'The camera could not start',
    detail: 'It may be in use by another app. Close that app, then turn the camera on again.',
  },
  'scan-error': {
    title: 'Camera scanning is not working',
    detail: 'Reload the page and turn the camera on again. If it keeps happening, use a reader or a barcode sled instead.',
  },
};

interface CameraPanelProps {
  /** Turns the beep off. The vibration and the highlight stay. */
  muted?: boolean;
  /**
   * Takes each read instead of the barcode bridge, for a form that wants the
   * value itself. Without it, a read goes wherever a sled read would. Returns
   * false for a read the form refuses, which then gets no beep or highlight.
   */
  onRead?: (read: CameraRead) => boolean;
}

export function CameraPanel({ muted = false, onRead }: CameraPanelProps) {
  const videoRef = useRef<HTMLVideoElement>(null);
  const [lastRead, setLastRead] = useState<string | null>(null);
  const [highlighted, setHighlighted] = useState(false);
  const highlightTimer = useRef<ReturnType<typeof setTimeout>>();
  const [feedback] = useState(createReadFeedback);

  useEffect(() => {
    // Opening Camera mode is usually a tap, which lets the sound start. If the
    // page opened in Camera mode, the next tap anywhere does.
    feedback.unlock();
    document.addEventListener('pointerup', feedback.unlock);
    return () => {
      document.removeEventListener('pointerup', feedback.unlock);
      clearTimeout(highlightTimer.current);
      feedback.close();
    };
  }, [feedback]);

  const handleRead = (read: CameraRead) => {
    // First, so feedback is only ever given for a read that was recorded.
    if (onRead) {
      if (!onRead(read)) return;
    } else {
      routeBarcodeRead(read);
    }
    feedback.signal({ sound: !muted });
    setLastRead(read.barcode);
    setHighlighted(true);
    clearTimeout(highlightTimer.current);
    highlightTimer.current = setTimeout(() => setHighlighted(false), HIGHLIGHT_MS);
  };

  const { status, mirrored } = useCameraScanner(videoRef, handleRead);
  const failure = FAILURE_COPY[status];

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
              Hold the barcode 15–25 cm (6–10 in) from the camera.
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
