/** Choose which page of a multi-page PDF becomes the map image. */

interface PdfPagePickerProps {
  fileName: string;
  pageCount: number;
  page: number;
  busy: boolean;
  onPage: (page: number) => void;
  onUse: () => void;
  onCancel: () => void;
}

export function PdfPagePicker({ fileName, pageCount, page, busy, onPage, onUse, onCancel }: PdfPagePickerProps) {
  return (
    <div className="flex flex-wrap items-center gap-2 rounded-lg border border-gray-200 dark:border-gray-700 p-3 text-sm">
      <span className="text-gray-600 dark:text-gray-300">
        {fileName} has {pageCount} pages. Use page
      </span>
      <select
        value={page}
        onChange={(e) => onPage(Number(e.target.value))}
        disabled={busy}
        className="rounded-md border border-gray-300 dark:border-gray-600 bg-white dark:bg-gray-900 px-2 py-1.5 text-sm text-gray-900 dark:text-gray-100"
        aria-label="PDF page"
        data-testid="location-map-pdf-page"
      >
        {Array.from({ length: pageCount }, (_, i) => i + 1).map((n) => (
          <option key={n} value={n}>
            {n}
          </option>
        ))}
      </select>
      <button
        type="button"
        onClick={onUse}
        disabled={busy}
        className="px-3 py-1.5 text-sm rounded bg-blue-600 text-white hover:bg-blue-700 disabled:opacity-50"
        data-testid="location-map-pdf-use"
      >
        {busy ? 'Converting…' : 'Use this page'}
      </button>
      <button
        type="button"
        onClick={onCancel}
        disabled={busy}
        className="px-3 py-1.5 text-sm rounded bg-gray-100 dark:bg-gray-700 text-gray-700 dark:text-gray-200 hover:bg-gray-200 dark:hover:bg-gray-600 disabled:opacity-50"
        data-testid="location-map-pdf-cancel"
      >
        Cancel
      </button>
    </div>
  );
}
