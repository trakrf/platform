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
 * tab starts it again. After a failure the camera stays off, even across tab
 * switches, until the component is mounted again (switching back to Camera
 * mode).
 */
import { useEffect, useRef, useState, type RefObject } from 'react';
import * as Sentry from '@sentry/react';
import { loadBarcodeDetector } from '@/lib/camera/zxing';
import { CAMERA_FORMATS, toSymbology } from '@/lib/camera/symbology';
import { createRepeatFilter } from '@/lib/camera/repeatFilter';
import { stripNumericLeadingZeros } from '@/lib/barcode/numeric';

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

/**
 * Permission and hardware outcomes are the user's to fix and are expected.
 * Anything else is a fault on our side (decoder missing, playback failing),
 * so it goes to the console and Sentry.
 */
function reportFailure(status: CameraStatus, err: unknown): void {
  if (status !== 'error' && status !== 'scan-error') return;
  console.error(`[camera] ${status}`, err);
  Sentry.captureException(err, { tags: { feature: 'camera-scan', status } });
}

export function useCameraScanner(
  videoRef: RefObject<HTMLVideoElement>,
  onRead: (read: CameraRead) => void,
): { status: CameraStatus; mirrored: boolean } {
  const supported = cameraSupported();
  const [status, setStatus] = useState<CameraStatus>('starting');
  const [mirrored, setMirrored] = useState(false);
  const [visible, setVisible] = useState(() => !document.hidden);
  // Set once the scanner has failed: a later tab switch must not restart it.
  const stoppedRef = useRef(false);
  // Lives as long as the component and pauses while the camera is off, so a
  // label still in view after a tab switch is not read a second time, however
  // long the tab was hidden.
  const [repeats] = useState(() => createRepeatFilter());

  // Set during render, not in an effect: a decode tick can fire between a
  // commit and its effects, and must not call the previous render's handler.
  const onReadRef = useRef(onRead);
  onReadRef.current = onRead;

  useEffect(() => {
    const onVisibility = () => setVisible(!document.hidden);
    document.addEventListener('visibilitychange', onVisibility);
    return () => document.removeEventListener('visibilitychange', onVisibility);
  }, []);

  useEffect(() => {
    if (!supported || !visible || stoppedRef.current) return;

    const video = videoRef.current;
    if (!video) {
      // Nothing to show the camera in, so don't open it.
      stoppedRef.current = true;
      reportFailure('scan-error', new Error('camera video element is missing'));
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

    // Turn the camera off and say why. It stays off until remount.
    const fail = (next: CameraStatus, err: unknown) => {
      cancelled = true;
      stoppedRef.current = true;
      release();
      reportFailure(next, err);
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

        // Only a camera that says it faces the user is mirrored, so moving
        // the label left moves it left on screen. A camera that reports no
        // facingMode is shown as-is: some browsers leave it out for the rear
        // camera, and a flipped rear view is worse than an unflipped webcam.
        const facing = opened.getVideoTracks()[0]?.getSettings().facingMode;
        setMirrored(facing === 'user');

        video.srcObject = opened;
        await video.play();
        if (cancelled) return;
        setStatus('scanning');

        let failures = 0;
        const tick = async () => {
          if (cancelled) return;
          if (video.readyState >= HAVE_CURRENT_DATA) {
            let codes: Awaited<ReturnType<typeof detector.detect>> = [];
            try {
              codes = await detector.detect(video);
              if (cancelled) return;
              failures = 0;
              // Only now can a label be seen again: the camera takes a while
              // to reopen, and that time must not count as out of view.
              repeats.resume();
            } catch (err) {
              if (cancelled) return;
              // One bad frame is not fatal; a run of them is.
              if (++failures >= MAX_DECODE_FAILURES) {
                fail('scan-error', err);
                return;
              }
            }
            // Outside the decode try: a throwing read handler is not a camera
            // failure, and must not stop the rest of the frame's reads.
            for (const code of codes) {
              if (!code.rawValue || !repeats.isNew(code.rawValue)) continue;
              try {
                onReadRef.current({
                  barcode: stripNumericLeadingZeros(code.rawValue),
                  symbology: toSymbology(code.format),
                });
              } catch (err) {
                console.error('[camera] read handler failed', err);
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
        fail(stream ? 'scan-error' : classifyCameraError(err), err);
      }
    };
    void start();

    return () => {
      cancelled = true;
      release();
      repeats.pause();
    };
  }, [supported, visible, videoRef, repeats]);

  return { status: supported ? status : 'unsupported', mirrored };
}
