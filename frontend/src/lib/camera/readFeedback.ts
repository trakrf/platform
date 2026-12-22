/**
 * Tells the user a camera read happened: a short beep and a vibration.
 *
 * Feedback is best effort. A browser may have no audio or no vibration
 * (iPhones have none), or may block sound until the user has tapped the page.
 * None of that may get in the way of the read, so nothing here throws.
 */
const BEEP_HZ = 1800;
const BEEP_S = 0.09;
const BEEP_VOLUME = 0.4;
const VIBRATE_MS = 50;

/** A beep the browser allows later than this after its read is dropped. */
const LATE_BEEP_MS = 300;

export interface ReadFeedback {
  /** Call from a tap, so the browser allows sound before the first read. */
  unlock: () => void;
  /** One new read. */
  signal: (opts: { sound: boolean }) => void;
  /** Releases the audio. A later call to the others opens it again. */
  close: () => void;
}

function playTone(ctx: AudioContext): void {
  const now = ctx.currentTime;
  const gain = ctx.createGain();
  // Ramp up and down: a tone that starts or stops dead clicks.
  gain.gain.setValueAtTime(0, now);
  gain.gain.linearRampToValueAtTime(BEEP_VOLUME, now + 0.005);
  gain.gain.exponentialRampToValueAtTime(0.001, now + BEEP_S);
  gain.connect(ctx.destination);

  const tone = ctx.createOscillator();
  tone.type = 'sine';
  tone.frequency.value = BEEP_HZ;
  tone.connect(gain);
  tone.start(now);
  tone.stop(now + BEEP_S);
}

const warn = (err: unknown) => console.warn('[camera] read feedback failed', err);

export function createReadFeedback(): ReadFeedback {
  let ctx: AudioContext | null = null;

  const context = (): AudioContext | null => {
    if (typeof AudioContext === 'undefined') return null;
    ctx ??= new AudioContext();
    return ctx;
  };

  const beep = () => {
    const audio = context();
    if (!audio) return;
    if (audio.state === 'running') {
      playTone(audio);
      return;
    }
    // Blocked until a tap, or interrupted by a call or an app switch. Tones
    // scheduled now would all sound at once when it resumes, so wait for it.
    const readAt = Date.now();
    audio
      .resume()
      .then(() => {
        if (Date.now() - readAt <= LATE_BEEP_MS) playTone(audio);
      })
      .catch(warn);
  };

  return {
    unlock: () => {
      try {
        const audio = context();
        if (audio && audio.state !== 'running') audio.resume().catch(warn);
      } catch (err) {
        warn(err);
      }
    },
    signal: ({ sound }) => {
      try {
        if (sound) beep();
      } catch (err) {
        warn(err);
      }
      try {
        navigator.vibrate?.(VIBRATE_MS);
      } catch (err) {
        warn(err);
      }
    },
    close: () => {
      ctx?.close().catch(warn);
      ctx = null;
    },
  };
}
