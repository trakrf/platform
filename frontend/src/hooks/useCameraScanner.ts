/**
 * Camera barcode scanning.
 *
 * Opens the device camera into the given <video>, decodes frames with the
 * lazily-loaded BarcodeDetector ponyfill, and hands each new read to onRead.
 * A label held in view is reported once (see repeatFilter).
 *
 * Lifecycle: the camera runs while the calling component is mounted and the
 * page is visible. Unmounting (leaving Camera mode) or hiding the tab stops
 * every track, so the browser's camera indicator goes off; coming back to the
 * tab starts it again.
 */
import { useEffect, useRef, useState, type RefObject } from 'react';
import { loadBarcodeDetector } from '@/lib/camera/zxing';
import { CAMERA_FORMATS, toSymbology } from '@/lib/camera/symbology';
import { createRepeatFilter } from '@/lib/camera/repeatFilter';

export type CameraStatus =
  | 'starting'
  | 'scanning'
  | 'denied'
  | 'no-camera'
  | 'unsupported'
  // The camera could not be opened for a reason other than the above.
  | 'error'
  // The camera opened, but decoding or playback failed.
  | 'scan-error';

export interface CameraRead {
  barcode: string;
  symbology: string;
}

/** Time between decode attempts. Decodes never overlap. */
export const DECODE_INTERVAL_MS = 120;

/**
 * A frame with no barcode resolves to an empty list; detect() only rejects
 * when decoding itself is broken. This many rejections in a row (about a
 * second) means it is not going to recover.
 */
export const MAX_DECODE_FAILURES = 10;

// HTMLMediaElement.HAVE_CURRENT_DATA
const HAVE_CURRENT_DATA = 2;

export function classifyCameraError(err: unknown): CameraStatus {
  const name = (err as { name?: string } | null)?.name;
  if (name === 'NotAllowedError' || name === 'SecurityError') return 'denied';
  if (name === 'NotFoundError' || name === 'OverconstrainedError') return 'no-camera';
  return 'error';
}

function cameraSupported(): boolean {
  return typeof navigator !== 'undefined' && !!navigator.mediaDevices?.getUserMedia;
}

function stopStream(stream: MediaStream): void {
  stream.getTracks().forEach((track) => track.stop());
}

export function useCameraScanner(
  videoRef: RefObject<HTMLVideoElement>,
  onRead: (read: CameraRead) => void,
): { status: CameraStatus; mirrored: boolean } {
  const supported = cameraSupported();
  const [status, setStatus] = useState<CameraStatus>('starting');
  const [mirrored, setMirrored] = useState(false);
  const [visible, setVisible] = useState(() => !document.hidden);

  const onReadRef = useRef(onRead);
  useEffect(() => {
    onReadRef.current = onRead;
  }, [onRead]);

  useEffect(() => {
    const onVisibility = () => setVisible(!document.hidden);
    document.addEventListener('visibilitychange', onVisibility);
    return () => document.removeEventListener('visibilitychange', onVisibility);
  }, []);

  useEffect(() => {
    if (!supported || !visible) return;

    const video = videoRef.current;
    if (!video) {
      // Nothing to show the camera in, so don't open it.
      setStatus('scan-error');
      return;
    }

    let cancelled = false;
    let stream: MediaStream | null = null;
    let timer: ReturnType<typeof setTimeout> | undefined;

    const release = () => {
      clearTimeout(timer);
      if (stream) stopStream(stream);
      stream = null;
      video.srcObject = null;
    };

    // Give up for good: turn the camera off and say why.
    const fail = (next: CameraStatus) => {
      cancelled = true;
      release();
      setStatus(next);
    };

    setStatus('starting');

    const start = async () => {
      try {
        const opened = await navigator.mediaDevices.getUserMedia({
          video: { facingMode: { ideal: 'environment' } },
          audio: false,
        });
        if (cancelled) {
          stopStream(opened);
          return;
        }
        stream = opened;

        const { BarcodeDetector } = await loadBarcodeDetector();
        if (cancelled) return;

        const detector = new BarcodeDetector({ formats: CAMERA_FORMATS });

        // A rear camera shows the scene as-is. Anything else (front camera,
        // laptop webcam, which often reports no facingMode) is mirrored so
        // moving the label left moves it left on screen.
        const facing = opened.getVideoTracks()[0]?.getSettings().facingMode;
        setMirrored(facing !== 'environment');

        video.srcObject = opened;
        await video.play();
        if (cancelled) return;
        setStatus('scanning');

        const isNew = createRepeatFilter();
        let failures = 0;
        const tick = async () => {
          if (cancelled) return;
          if (video.readyState >= HAVE_CURRENT_DATA) {
            try {
              const codes = await detector.detect(video);
              if (cancelled) return;
              failures = 0;
              for (const code of codes) {
                if (!code.rawValue || !isNew(code.rawValue)) continue;
                onReadRef.current({
                  barcode: code.rawValue,
                  symbology: toSymbology(code.format),
                });
              }
            } catch {
              if (cancelled) return;
              // One bad frame is not fatal; a run of them is.
              if (++failures >= MAX_DECODE_FAILURES) {
                fail('scan-error');
                return;
              }
            }
          }
          timer = setTimeout(tick, DECODE_INTERVAL_MS);
        };
        void tick();
      } catch (err) {
        // Our own teardown (unmount, tab hidden) interrupts getUserMedia or
        // play() with an AbortError. That is not a failure to report.
        if (cancelled) return;
        // Before the stream opens, the cause is permission or hardware. After
        // it, the cause is ours: the decoder did not load or playback failed.
        fail(stream ? 'scan-error' : classifyCameraError(err));
      }
    };
    void start();

    return () => {
      cancelled = true;
      release();
    };
  }, [supported, visible, videoRef]);

  return { status: supported ? status : 'unsupported', mirrored };
}
