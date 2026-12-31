import { useEffect, useRef, useState } from 'react';
import { useCameraScanner, type CameraRead, type CameraStatus } from '@/hooks/useCameraScanner';
import { createReadFeedback } from '@/lib/camera/readFeedback';
import { routeBarcodeRead } from '@/lib/device/barcode-bridge';

/**
 * Camera decoding plus the feedback on each read, shared by the camera panel
 * and the phone's full-screen camera on the Scan page.
 *
 * Reads go through routeBarcodeRead, so they land wherever a sled barcode read
 * would, unless onRead takes them. Each new read beeps, vibrates, and lights
 * the viewfinder up for a moment, and its value becomes the last read.
 */

const HIGHLIGHT_MS = 400;

/** Shown under the viewfinder until the first read. */
export const CAMERA_HINT = 'Hold the barcode 15–25 cm (6–10 in) from the camera.';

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

interface CameraReadsOptions {
  /** Turns the beep off. The vibration and the highlight stay. */
  muted?: boolean;
  /**
   * Takes each read instead of the barcode bridge, for a form that wants the
   * value itself. Without it, a read goes wherever a sled read would. Returns
   * false for a read the form refuses, which then gets no beep or highlight.
   */
  onRead?: (read: CameraRead) => boolean;
}

export function useCameraReads({ muted = false, onRead }: CameraReadsOptions = {}) {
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

  return { videoRef, status, mirrored, lastRead, highlighted, failure: FAILURE_COPY[status] };
}
