/**
 * Camera barcode scanning (TRA-1334).
 *
 * Opens the device camera into the given <video>, decodes frames with the
 * lazily-loaded BarcodeDetector ponyfill, and hands each new read to onRead.
 *
 * Lifecycle: the camera runs while the calling component is mounted and the
 * page is visible. Unmounting (leaving Camera mode) or hiding the tab stops
 * every track, so the browser's camera indicator goes off; coming back to the
 * tab starts it again.
 */
import { useEffect, useRef, useState, type RefObject } from 'react';
import { loadBarcodeDetector } from '@/lib/camera/zxing';
import { CAMERA_FORMATS, toSymbology } from '@/lib/camera/symbology';

export type CameraStatus =
  | 'starting'
  | 'scanning'
  | 'denied'
  | 'no-camera'
  | 'unsupported'
  | 'error';

export interface CameraRead {
  barcode: string;
  symbology: string;
}

/**
 * Time between decode attempts. Decodes never overlap. A label held in view is
 * reported on every successful decode; repeat-read handling comes later.
 */
export const DECODE_INTERVAL_MS = 120;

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
    let cancelled = false;
    let stream: MediaStream | null = null;
    let timer: ReturnType<typeof setTimeout> | undefined;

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
        if (cancelled || !video) return;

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

        const tick = async () => {
          if (cancelled) return;
          if (video.readyState >= HAVE_CURRENT_DATA) {
            try {
              const codes = await detector.detect(video);
              if (cancelled) return;
              for (const code of codes) {
                if (!code.rawValue) continue;
                onReadRef.current({
                  barcode: code.rawValue,
                  symbology: toSymbology(code.format),
                });
              }
            } catch {
              // One frame failing to decode is not fatal; try the next.
            }
          }
          timer = setTimeout(tick, DECODE_INTERVAL_MS);
        };
        void tick();
      } catch (err) {
        if (cancelled) return;
        // Once the stream is open, a failure is ours (decoder load, play()),
        // not a permission or hardware problem.
        setStatus(stream ? 'error' : classifyCameraError(err));
      }
    };
    void start();

    return () => {
      cancelled = true;
      clearTimeout(timer);
      if (stream) stopStream(stream);
      if (video) video.srcObject = null;
    };
  }, [supported, visible, videoRef]);

  return { status: supported ? status : 'unsupported', mirrored };
}
