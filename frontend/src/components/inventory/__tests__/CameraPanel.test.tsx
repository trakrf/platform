import '@testing-library/jest-dom';
import { describe, it, expect, afterEach } from 'vitest';
import { render, screen, cleanup } from '@testing-library/react';
import { CameraPanel } from '../CameraPanel';

afterEach(cleanup);

describe('CameraPanel (TRA-1333 placeholder)', () => {
  it('says the camera is coming soon', () => {
    render(<CameraPanel />);
    expect(screen.getByTestId('camera-panel')).toHaveTextContent(/camera coming soon/i);
  });
});
