import { useRef } from 'react';
import { Camera, CameraOff } from 'lucide-react';
import { useCameraScanner, type CameraStatus } from '@/hooks/useCameraScanner';
import { routeBarcodeRead } from '@/lib/device/barcode-bridge';

/**
 * Camera mode's panel on the Scan and Kits screens: viewfinder and decoding.
 *
 * Reads go through routeBarcodeRead, so they land wherever a sled barcode read
 * would. The panel is only rendered in Camera mode; unmounting it is what
 * releases the camera.
 */

const FAILURE_COPY: Partial<Record<CameraStatus, { title: string; detail: string }>> = {
  denied: {
    title: 'Camera access is blocked',
    detail: 'Allow camera access for this site in your browser settings, then switch to Camera mode again.',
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
    detail: 'It may be in use by another app. Close that app, then switch to Camera mode again.',
  },
  'scan-error': {
    title: 'Camera scanning is not working',
    detail: 'Reload the page and switch to Camera mode again. If it keeps happening, use a reader or a barcode sled instead.',
  },
};

export function CameraPanel() {
  const videoRef = useRef<HTMLVideoElement>(null);
  const { status, mirrored } = useCameraScanner(videoRef, routeBarcodeRead);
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
        <p className="flex items-center gap-2 px-4 py-2 text-sm text-gray-600 dark:text-gray-400">
          <Camera className="w-4 h-4 flex-shrink-0" aria-hidden="true" />
          Hold the barcode 15–25 cm (6–10 in) from the camera.
        </p>
      )}
    </div>
  );
}
