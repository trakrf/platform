import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import { createReadFeedback } from './readFeedback';
import { FakeAudioContext } from './testAudioContext';

beforeEach(() => {
  FakeAudioContext.reset();
  vi.stubGlobal('AudioContext', FakeAudioContext);
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
  vi.restoreAllMocks();
  Reflect.deleteProperty(navigator, 'vibrate');
});

function stubVibrate(vibrate: () => boolean) {
  Object.defineProperty(navigator, 'vibrate', { configurable: true, value: vibrate });
}

describe('createReadFeedback', () => {
  it('beeps once and vibrates for 50 ms', () => {
    const vibrate = vi.fn(() => true);
    stubVibrate(vibrate);
    createReadFeedback().signal({ sound: true });
    expect(FakeAudioContext.beeps).toBe(1);
    expect(vibrate.mock.calls).toEqual([[50]]);
  });

  it('vibrates without a beep when the sound is off', () => {
    const vibrate = vi.fn(() => true);
    stubVibrate(vibrate);
    createReadFeedback().signal({ sound: false });
    expect(FakeAudioContext.beeps).toBe(0);
    expect(vibrate).toHaveBeenCalledTimes(1);
  });

  it('uses one audio context for every beep', () => {
    const feedback = createReadFeedback();
    feedback.signal({ sound: true });
    feedback.signal({ sound: true });
    expect(FakeAudioContext.beeps).toBe(2);
    expect(FakeAudioContext.instances).toHaveLength(1);
  });

  it('does nothing, quietly, in a browser with no audio or vibration', () => {
    vi.stubGlobal('AudioContext', undefined);
    const feedback = createReadFeedback();
    expect(() => {
      feedback.unlock();
      feedback.signal({ sound: true });
      feedback.close();
    }).not.toThrow();
  });

  it('never throws when the beep or the vibration fails', () => {
    vi.spyOn(console, 'warn').mockImplementation(() => {});
    vi.stubGlobal('AudioContext', class {
      constructor() {
        throw new Error('no audio device');
      }
    });
    stubVibrate(() => {
      throw new Error('blocked');
    });
    expect(() => createReadFeedback().signal({ sound: true })).not.toThrow();
  });

  it('beeps once a blocked context is allowed to run', async () => {
    FakeAudioContext.initialState = 'suspended';
    createReadFeedback().signal({ sound: true });
    expect(FakeAudioContext.beeps).toBe(0);
    await FakeAudioContext.instances[0].allow();
    expect(FakeAudioContext.beeps).toBe(1);
  });

  it('drops a beep that is allowed only long after its read', async () => {
    vi.useFakeTimers();
    FakeAudioContext.initialState = 'suspended';
    createReadFeedback().signal({ sound: true });
    vi.advanceTimersByTime(5000);
    await FakeAudioContext.instances[0].allow();
    expect(FakeAudioContext.beeps).toBe(0);
  });

  it('unlocks the sound ahead of the first read', async () => {
    FakeAudioContext.initialState = 'suspended';
    const feedback = createReadFeedback();
    feedback.unlock();
    await FakeAudioContext.instances[0].allow();
    feedback.signal({ sound: true });
    expect(FakeAudioContext.beeps).toBe(1);
  });

  it('closes its context, and opens a new one if used again', () => {
    const feedback = createReadFeedback();
    feedback.signal({ sound: true });
    feedback.close();
    expect(FakeAudioContext.instances[0].state).toBe('closed');
    feedback.signal({ sound: true });
    expect(FakeAudioContext.instances).toHaveLength(2);
    expect(FakeAudioContext.beeps).toBe(2);
  });
});
