/**
 * Leading zeros on numeric barcodes.
 *
 * The CS108 sled strips them, and the camera must match it, or one printed
 * label reads as two values. Lives apart from the worker parser so the camera
 * hook and the sled parser share one rule.
 */

/**
 * Strip the leading zeros from an all-digit barcode, keeping at least one
 * digit. A value with any other character is returned unchanged.
 *
 *   "0024600017077" -> "24600017077"   "000" -> "0"   "00A12" -> "00A12"
 */
export function stripNumericLeadingZeros(value: string): string {
  if (!/^\d+$/.test(value)) return value;
  return value.replace(/^0+(?=\d)/, '');
}
