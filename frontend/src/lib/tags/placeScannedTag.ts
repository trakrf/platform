import type { TagInput } from '@/types/assets';

/**
 * Where a scanned tag value goes in a form's tag rows: the first blank row
 * that is not a saved tag, else a new row at the end. Returns null when the
 * value is already in the list.
 */
export function placeScannedTag(
  rows: TagInput[],
  value: string,
): { rows: TagInput[]; index: number } | null {
  if (rows.some((t) => t.value === value)) return null;
  const blank = rows.findIndex((t) => t.id === undefined && t.value.trim() === '');
  if (blank === -1) {
    return { index: rows.length, rows: [...rows, { type: 'rfid', value }] };
  }
  return {
    index: blank,
    rows: rows.map((t, i) => (i === blank ? { ...t, value, conflict: undefined } : t)),
  };
}
