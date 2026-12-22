import { useRef } from 'react';
import { Camera, Loader2, Plus, QrCode, X } from 'lucide-react';
import { CameraPanel } from '@/components/inventory/CameraPanel';
import type { CameraRead } from '@/hooks/useCameraScanner';

interface TagSectionHeaderProps {
  /** A reader is connected, so its Scan button is offered. */
  readerConnected: boolean;
  /** A reader scan is running. */
  isScanning: boolean;
  /** A tag row has focus. The reader's Scan fills that row, so it needs one. */
  rowFocused: boolean;
  onStartScan: () => void;
  onStopScan: () => void;
  cameraOpen: boolean;
  onToggleCamera: () => void;
  onAddTag: () => void;
  disabled: boolean;
}

/** The tag list's label and its buttons: reader Scan, Camera and Add Tag. */
export function TagSectionHeader({
  readerConnected,
  isScanning,
  rowFocused,
  onStartScan,
  onStopScan,
  cameraOpen,
  onToggleCamera,
  onAddTag,
  disabled,
}: TagSectionHeaderProps) {
  return (
    <div className="flex items-center justify-between mb-4">
      <label className="block text-sm font-medium text-gray-700 dark:text-gray-300">
        RFID Tags
      </label>
      <div className="flex items-center gap-2">
        {readerConnected && (
          <button
            type="button"
            onMouseDown={(e) => {
              // Prevent blur from firing before click - keeps focus in tag input
              if (rowFocused) {
                e.preventDefault();
              }
            }}
            onClick={isScanning ? onStopScan : onStartScan}
            disabled={disabled || (!isScanning && !rowFocused)}
            className={`flex items-center gap-1 px-3 py-1.5 text-sm font-medium rounded-lg transition-colors disabled:opacity-50 ${
              isScanning
                ? 'text-red-600 hover:text-red-700 dark:text-red-400 hover:bg-red-50 dark:hover:bg-red-900/20'
                : rowFocused
                  ? 'text-green-600 hover:text-green-700 dark:text-green-400 hover:bg-green-50 dark:hover:bg-green-900/20'
                  : 'text-gray-400 dark:text-gray-500 cursor-not-allowed'
            }`}
            title={!rowFocused && !isScanning ? 'Click in a tag field first' : undefined}
          >
            {isScanning ? (
              <>
                <Loader2 className="w-4 h-4 animate-spin" />
                Cancel
              </>
            ) : (
              <>
                <QrCode className="w-4 h-4" />
                Scan
              </>
            )}
          </button>
        )}
        <button
          type="button"
          onClick={onToggleCamera}
          disabled={disabled}
          aria-pressed={cameraOpen}
          className="flex items-center gap-1 px-3 py-1.5 text-sm font-medium text-blue-600 hover:text-blue-700 dark:text-blue-400 dark:hover:text-blue-300 hover:bg-blue-50 dark:hover:bg-blue-900/20 aria-pressed:bg-blue-50 dark:aria-pressed:bg-blue-900/20 rounded-lg transition-colors disabled:opacity-50"
        >
          <Camera className="w-4 h-4" />
          Camera
        </button>
        <button
          type="button"
          onClick={onAddTag}
          disabled={disabled}
          className="flex items-center gap-1 px-3 py-1.5 text-sm font-medium text-blue-600 hover:text-blue-700 dark:text-blue-400 dark:hover:text-blue-300 hover:bg-blue-50 dark:hover:bg-blue-900/20 rounded-lg transition-colors disabled:opacity-50"
        >
          <Plus className="w-4 h-4" />
          Add Tag
        </button>
      </div>
    </div>
  );
}

/** Shown while a reader scan waits for a barcode. */
export function ReaderScanningHint() {
  return (
    <div className="flex items-center gap-2 mb-4 p-3 bg-blue-50 dark:bg-blue-900/20 rounded-lg">
      <Loader2 className="w-4 h-4 animate-spin text-blue-600 dark:text-blue-400" />
      <span className="text-sm text-blue-600 dark:text-blue-400">
        Scanning barcode... Point at tag barcode
      </span>
    </div>
  );
}

interface TagCameraProps {
  /** Returns false for a read the form refuses. */
  onRead: (read: CameraRead) => boolean;
  onClose: () => void;
}

/**
 * The camera, opened inside the form rather than over it: the form is already
 * a modal, and the tag rows it fills stay in view just below.
 */
export function TagCamera({ onRead, onClose }: TagCameraProps) {
  // One read per opening. The form closes the camera after it, but other
  // codes decoded in the same frame still arrive and must not replace it.
  const taken = useRef(false);
  const takeFirstRead = (read: CameraRead) => {
    if (taken.current) return false;
    taken.current = onRead(read);
    return taken.current;
  };

  return (
    <div className="mb-4 space-y-2">
      <CameraPanel onRead={takeFirstRead} />
      <div className="flex justify-end">
        <button
          type="button"
          onClick={onClose}
          className="flex items-center gap-1 px-3 py-1.5 text-sm font-medium text-gray-600 hover:text-gray-800 dark:text-gray-400 dark:hover:text-gray-200 hover:bg-gray-100 dark:hover:bg-gray-800 rounded-lg transition-colors"
        >
          <X className="w-4 h-4" />
          Close camera
        </button>
      </div>
    </div>
  );
}
