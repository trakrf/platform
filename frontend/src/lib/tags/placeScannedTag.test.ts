import { describe, it, expect } from 'vitest';
import type { TagInput } from '@/types/assets';
import { placeScannedTag } from './placeScannedTag';

const row = (value: string, id?: number): TagInput => ({ id, type: 'rfid', value });

describe('placeScannedTag', () => {
  it('fills the first blank row', () => {
    const placed = placeScannedTag([row('A'), row(''), row('')], 'NEW');
    expect(placed).toEqual({ index: 1, rows: [row('A'), { ...row('NEW'), conflict: undefined }, row('')] });
  });

  it('adds a row when none is blank', () => {
    expect(placeScannedTag([row('A')], 'NEW')).toEqual({ index: 1, rows: [row('A'), row('NEW')] });
  });

  it('counts a row of spaces as blank', () => {
    expect(placeScannedTag([row('  ')], 'NEW')?.index).toBe(0);
  });

  it('never writes into a saved tag', () => {
    expect(placeScannedTag([row('', 11)], 'NEW')).toEqual({ index: 1, rows: [row('', 11), row('NEW')] });
  });

  it('refuses a value already in the list', () => {
    expect(placeScannedTag([row('NEW'), row('')], 'NEW')).toBeNull();
  });
});
