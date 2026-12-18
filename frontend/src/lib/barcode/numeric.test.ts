import { describe, it, expect } from 'vitest';
import { stripNumericLeadingZeros } from './numeric';

describe('stripNumericLeadingZeros', () => {
  it.each([
    ['0024600017077', '24600017077'], // UPC-A as the camera decodes it: EAN-13 with an extra zero
    ['024600017077', '24600017077'],
    ['000', '0'],
    ['7', '7'],
    ['', ''],
  ])('strips a numeric value: %j -> %j', (value, want) => {
    expect(stripNumericLeadingZeros(value)).toBe(want);
  });

  it.each(['00A12', 'ABC-123', '0012-AB', ' 0012'])('leaves %j unchanged', (value) => {
    expect(stripNumericLeadingZeros(value)).toBe(value);
  });
});
