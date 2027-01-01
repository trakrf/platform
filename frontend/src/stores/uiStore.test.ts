import { describe, it, expect, beforeEach } from 'vitest';
import { useUIStore } from './uiStore';

describe('UIStore - scan tab mode (TRA-1031)', () => {
  beforeEach(() => {
    useUIStore.setState({ scanTabMode: 'rfid' });
  });

  it('defaults to rfid', () => {
    expect(useUIStore.getState().scanTabMode).toBe('rfid');
  });

  it('setScanTabMode switches to barcode', () => {
    useUIStore.getState().setScanTabMode('barcode');
    expect(useUIStore.getState().scanTabMode).toBe('barcode');
  });
});

describe('UIStore - leaving Camera mode', () => {
  beforeEach(() => {
    useUIStore.setState({ scanTabMode: 'rfid', scanTabModeBeforeCamera: 'rfid' });
  });

  it('goes back to the mode used before Camera', () => {
    const s = useUIStore.getState();
    s.setScanTabMode('barcode');
    s.setScanTabMode('camera');
    useUIStore.getState().leaveCameraMode();
    expect(useUIStore.getState().scanTabMode).toBe('barcode');
  });

  it('goes to RFID when Camera was the first mode', () => {
    useUIStore.setState({ scanTabMode: 'camera', scanTabModeBeforeCamera: 'rfid' });
    useUIStore.getState().leaveCameraMode();
    expect(useUIStore.getState().scanTabMode).toBe('rfid');
  });

  it('picking Camera twice keeps the earlier mode', () => {
    const s = useUIStore.getState();
    s.setScanTabMode('barcode');
    s.setScanTabMode('camera');
    s.setScanTabMode('camera');
    useUIStore.getState().leaveCameraMode();
    expect(useUIStore.getState().scanTabMode).toBe('barcode');
  });
});
