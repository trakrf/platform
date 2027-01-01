import { describe, it, expect } from 'vitest';
import { sheetHeights, snapAfterDrag, tapTarget, releaseVelocity } from './sheetGeometry';

const h = (rows: number) => sheetHeights({ viewportPx: 844, headerPx: 120, rowCount: rows });

describe('sheetHeights', () => {
  it('empty list: header plus the empty line', () => expect(h(0)).toEqual({ strip: 120, auto: 190, full: 788 }));
  it('grows a row per read', () => expect(h(3).auto).toBe(315));
  it('stops at half the screen', () => expect(h(20).auto).toBe(422));
  it('auto never below strip on a tiny screen', () =>
    expect(sheetHeights({ viewportPx: 200, headerPx: 120, rowCount: 5 }).auto).toBe(120));
  it('full never below auto on a tiny screen', () =>
    expect(sheetHeights({ viewportPx: 150, headerPx: 120, rowCount: 5 }).full).toBe(120));
});

describe('snapAfterDrag', () => {
  it('slow drag snaps to the nearest height', () => {
    expect(snapAfterDrag('auto', 700, 0, h(3))).toBe('full');
    expect(snapAfterDrag('full', 330, 0, h(3))).toBe('auto');
    expect(snapAfterDrag('auto', 150, 0, h(3))).toBe('strip');
  });

  it('a fast flick moves one step', () => {
    expect(snapAfterDrag('strip', 140, 0.8, h(3))).toBe('auto');
    expect(snapAfterDrag('full', 700, -0.8, h(3))).toBe('auto');
    expect(snapAfterDrag('auto', 300, -0.8, h(3))).toBe('strip');
    expect(snapAfterDrag('full', 788, 0.9, h(3))).toBe('full');
    expect(snapAfterDrag('strip', 120, -0.9, h(3))).toBe('strip');
    // dragged from strip almost to full, then flicked up: stays full, doesn't drop back to auto
    expect(snapAfterDrag('strip', 760, 0.8, h(3))).toBe('full');
  });
});

describe('tapTarget', () => {
  it('opens to full, and full goes back to auto', () => {
    expect(tapTarget('strip')).toBe('full');
    expect(tapTarget('auto')).toBe('full');
    expect(tapTarget('full')).toBe('auto');
  });
});

describe('releaseVelocity', () => {
  it('uses the last 100 ms of a steady drag', () =>
    expect(releaseVelocity([{ t: 0, y: 500 }, { t: 50, y: 450 }, { t: 100, y: 400 }], 110, 390)).toBeCloseTo(1));
  it('is zero after a pause before letting go', () =>
    expect(releaseVelocity([{ t: 0, y: 500 }, { t: 50, y: 400 }], 300, 400)).toBe(0));
  it('catches a one-frame flick after holding still', () =>
    expect(releaseVelocity([{ t: 0, y: 500 }, { t: 150, y: 450 }], 150, 400)).toBeCloseTo(0.667, 2));
  it('is negative moving down', () =>
    expect(releaseVelocity([{ t: 0, y: 400 }, { t: 50, y: 450 }], 60, 470)).toBeLessThan(0));
});
