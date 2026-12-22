/**
 * Stand-in for the browser's AudioContext in tests: counts the tones started,
 * and can start out blocked, as a browser does before the first tap.
 */
export class FakeAudioContext {
  static instances: FakeAudioContext[] = [];
  static beeps = 0;
  static initialState: 'running' | 'suspended' = 'running';

  static reset(): void {
    FakeAudioContext.instances = [];
    FakeAudioContext.beeps = 0;
    FakeAudioContext.initialState = 'running';
  }

  state: 'running' | 'suspended' | 'closed' = FakeAudioContext.initialState;
  currentTime = 0;
  destination = {};
  private waiting: Array<() => void> = [];

  constructor() {
    FakeAudioContext.instances.push(this);
  }

  /** The browser lets the context run, as it does after a tap. */
  async allow(): Promise<void> {
    this.state = 'running';
    this.waiting.splice(0).forEach((resolve) => resolve());
    await Promise.resolve();
  }

  resume(): Promise<void> {
    if (this.state === 'running') return Promise.resolve();
    return new Promise((resolve) => this.waiting.push(resolve));
  }

  close(): Promise<void> {
    this.state = 'closed';
    return Promise.resolve();
  }

  createOscillator() {
    return {
      type: 'sine',
      frequency: { value: 0 },
      connect: () => {},
      start: () => {
        FakeAudioContext.beeps += 1;
      },
      stop: () => {},
    };
  }

  createGain() {
    return {
      gain: {
        setValueAtTime: () => {},
        linearRampToValueAtTime: () => {},
        exponentialRampToValueAtTime: () => {},
      },
      connect: () => {},
    };
  }
}
