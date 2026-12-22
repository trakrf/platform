import React, { useState, useEffect } from 'react';
import type { Asset, CreateAssetRequest, UpdateAssetRequest, TagInput } from '@/types/assets';
import { validateDateRange } from '@/lib/asset/validators';
import { isPersonAsset, withPersonFlag } from '@/lib/asset/person';
import { ErrorBanner } from '@/components/shared';
import { useDeviceStore } from '@/stores';
import { useScanToInput } from '@/hooks/useScanToInput';
import { ReaderMode } from '@/worker/types/reader';
import { checkTagConflict } from '@/lib/tags/conflictCheck';
import { Plus, QrCode, Loader2 } from 'lucide-react';
import toast from 'react-hot-toast';
import { TagInputRow } from './TagInputRow';

interface AssetFormProps {
  mode: 'create' | 'edit';
  asset?: Asset;
  onSubmit: (data: CreateAssetRequest | UpdateAssetRequest) => Promise<void>;
  onCancel: () => void;
  loading?: boolean;
  error?: string | null;
  /** A scanned tag to attach to the new asset. Create mode only. */
  initialTagValue?: string;
}

export function AssetForm({ mode, asset, onSubmit, onCancel, loading = false, error, initialTagValue }: AssetFormProps) {
  // TRA-799: asset location is fact data, not a writable field on the form.
  const [formData, setFormData] = useState({
    external_key: asset?.external_key || '',
    name: asset?.name || '',
    description: asset?.description || '',
    valid_from: asset?.valid_from?.split('T')[0] || new Date().toISOString().split('T')[0],
    valid_to: asset?.valid_to?.split('T')[0] || '',
    is_active: asset?.is_active ?? true,
    person: isPersonAsset(asset?.metadata),
  });

  const [fieldErrors, setFieldErrors] = useState<Record<string, string>>({});
  const [submitError, setSubmitError] = useState<string | null>(null);
  const [tagInputs, setTagInputs] = useState<TagInput[]>([]);

  // Barcode scanning for RFID tags
  const isConnected = useDeviceStore((s) => s.isConnected);
  const [isScanning, setIsScanning] = useState(false);
  const [focusedTagIndex, setFocusedTagIndex] = useState<number | null>(null);
  const [autoFocusIndex, setAutoFocusIndex] = useState<number | null>(null);

  const { startBarcodeScan, stopScan, setFocused } = useScanToInput({
    onScan: (epc) => handleBarcodeScan(epc),
    onPreview: (value) => {
      // Live preview: update focused tag input value directly (no API calls)
      if (focusedTagIndex !== null) {
        setTagInputs((prev) => {
          const updated = [...prev];
          if (updated[focusedTagIndex]) {
            updated[focusedTagIndex] = { ...updated[focusedTagIndex], value };
          }
          return updated;
        });
      }
    },
    autoStop: true,
    returnMode: ReaderMode.BARCODE,
    triggerEnabled: true,
  });

  // Sync focus state with hook for trigger scanning
  useEffect(() => {
    setFocused(focusedTagIndex !== null);
  }, [focusedTagIndex, setFocused]);

  useEffect(() => {
    if (asset && mode === 'edit') {
      setFormData({
        external_key: asset.external_key,
        name: asset.name,
        description: asset.description ?? '',
        valid_from: asset.valid_from?.split('T')[0] || '',
        valid_to: asset.valid_to?.split('T')[0] || '',
        is_active: asset.is_active,
        person: isPersonAsset(asset.metadata),
      });
      // Initialize tags from existing asset + add blank row for new entry
      const existingTags = (asset.tags || []).map((id) => ({
        id: id.id,
        type: 'rfid' as const,
        value: id.value,
      }));
      setTagInputs([...existingTags, { type: 'rfid', value: '' }]);
      // Auto-focus removed - only Add Tag button triggers focus
    } else if (mode === 'create') {
      // One tag row: the scanned tag if there is one, else blank. Asset ID stays
      // empty so the backend generates one; a tag number isn't an asset ID.
      setTagInputs([{ type: 'rfid', value: initialTagValue ?? '' }]);
      // A scanned tag never blurs, so check it here, before the asset is created.
      // Apply the answer only if row 0 still holds that tag: the user may have
      // edited or removed it while the lookup ran.
      if (initialTagValue) {
        void checkTagConflict(initialTagValue).then((message) =>
          setTagInputs((prev) =>
            prev.map((t, i) =>
              i === 0 && t.value === initialTagValue ? { ...t, conflict: message ?? undefined } : t,
            ),
          ),
        );
      }
    }
  }, [asset, mode, initialTagValue]);

  // Handle barcode scan for tags
  const handleBarcodeScan = async (epc: string) => {
    setIsScanning(false);
    if (!epc || epc.trim() === '') {
      toast.error('No tag data received from scanner');
      return;
    }

    // Trigger scan into the focused row.
    if (focusedTagIndex !== null && tagInputs[focusedTagIndex]) {
      if (tagInputs.some((t, i) => i !== focusedTagIndex && t.value === epc)) {
        toast.error('This tag is already in the list');
        return;
      }
      const index = focusedTagIndex;
      setTagInputs((prev) =>
        prev.map((t, i) => (i === index ? { ...t, value: epc, conflict: undefined } : t)),
      );
      void runConflictCheck(index, epc);
      return;
    }

    // Button-initiated scan: append a new row.
    if (tagInputs.some((t) => t.value === epc)) {
      toast.error('This tag is already in the list');
      return;
    }
    const newIndex = tagInputs.length;
    setTagInputs([...tagInputs, { type: 'rfid', value: epc }]);
    void runConflictCheck(newIndex, epc);
  };

  const applyConflict = (index: number, message: string | undefined) => {
    setTagInputs((prev) =>
      prev.map((t, i) => (i === index ? { ...t, conflict: message } : t)),
    );
  };

  const runConflictCheck = async (index: number, value: string) => {
    const trimmed = value.trim();
    if (!trimmed) {
      applyConflict(index, undefined);
      return;
    }
    // A duplicate of another row in this same form is a different kind of
    // conflict — warn inline rather than firing the cross-entity lookup.
    if (tagInputs.some((t, i) => i !== index && t.value === trimmed)) {
      applyConflict(index, "This value is already in this form's tag list — remove the duplicate.");
      return;
    }
    const self =
      mode === 'edit' && asset?.id != null
        ? { entityType: 'asset' as const, entityId: asset.id }
        : undefined;
    const message = await checkTagConflict(trimmed, self);
    applyConflict(index, message ?? undefined);
  };

  const handleTagBlur = (index: number) => {
    setFocusedTagIndex(null);
    const input = tagInputs[index];
    if (input) void runConflictCheck(index, input.value);
  };

  const handleStartScan = () => {
    setIsScanning(true);
    startBarcodeScan();
  };

  const handleStopScan = () => {
    setIsScanning(false);
    stopScan();
  };

  const validateForm = (): boolean => {
    const errors: Record<string, string> = {};

    // Asset ID is optional - backend auto-generates if empty
    // Only validate format if a value is provided
    if (formData.external_key.trim() && !/^[a-zA-Z0-9-_]+$/.test(formData.external_key)) {
      errors.external_key = 'Asset ID must contain only letters, numbers, hyphens, and underscores';
    }

    if (!formData.name.trim()) {
      errors.name = 'Name is required';
    } else if (formData.name.trim().length < 2) {
      errors.name = 'Name must be at least 2 characters';
    }

    // Date range validation
    const dateError = validateDateRange(formData.valid_from, formData.valid_to || null);
    if (dateError) {
      errors.valid_to = dateError;
    }

    setFieldErrors(errors);
    return Object.keys(errors).length === 0;
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setSubmitError(null);

    if (!validateForm()) {
      return;
    }

    // Wrap payload build + onSubmit so any synchronous throw (e.g. a null
    // coercion bug like TRA-820's `null.trim()`) surfaces as a visible
    // banner instead of an unhandled promise rejection swallowed by the
    // browser console. The outer modal's try/catch only sees errors thrown
    // *inside* onSubmit; pre-onSubmit throws need their own surface.
    try {
      const toRFC3339 = (dateStr: string): string => {
        if (!dateStr.includes('T')) {
          return `${dateStr}T00:00:00Z`;
        }
        return dateStr;
      };

      // Filter out empty tags and include in request
      const validTags = tagInputs.filter((id) => id.value.trim() !== '');

      // Omit external_key entirely when blank on create — the backend
      // auto-mints ASSET-NNNN only on absence; an explicit empty string is
      // rejected as 400 too_short (TRA-650 / BB23 F3).
      //
      // On edit, external_key is immutable on PATCH (TRA-664 / BB26 D7) — the
      // backend returns 400 immutable_field if it appears in the body. Omit
      // it from the update payload; the rename operation is the dedicated
      // path for mutating the natural key.
      const trimmedExternalKey = formData.external_key.trim();
      const includeExternalKey = mode === 'create' && trimmedExternalKey !== '';
      // TRA-649 / BB23 F2: the body date validator now rejects empty strings.
      // Omit valid_from when blank so the backend applies its server default;
      // send valid_to as null when blank to clear the column.
      // description: nullable + minLength:1 server-side. Send null when the
      // form is blank so create succeeds and PATCH explicitly clears the
      // column; never send an empty string.
      const description = formData.description.trim() === '' ? null : formData.description;
      const data: CreateAssetRequest | UpdateAssetRequest = {
        ...(includeExternalKey ? { external_key: formData.external_key } : {}),
        name: formData.name,
        description,
        ...(formData.valid_from ? { valid_from: toRFC3339(formData.valid_from) } : {}),
        valid_to: formData.valid_to ? toRFC3339(formData.valid_to) : null,
        is_active: formData.is_active,
        metadata: withPersonFlag(mode === 'edit' ? asset?.metadata : undefined, formData.person),
      };

      // Include tags for the modal to handle (modal extracts and processes separately)
      await onSubmit({ ...data, tags: validTags } as unknown as CreateAssetRequest | UpdateAssetRequest);
    } catch (err) {
      const message = err instanceof Error ? err.message : 'Failed to save asset';
      setSubmitError(message);
    }
  };

  const handleChange = (field: string, value: any) => {
    setFormData((prev) => ({ ...prev, [field]: value }));
    if (fieldErrors[field]) {
      setFieldErrors((prev) => {
        const updated = { ...prev };
        delete updated[field];
        return updated;
      });
    }
  };

  return (
    <form onSubmit={handleSubmit} className="space-y-6">
      <ErrorBanner error={submitError ?? error ?? null} />

      <div className="grid grid-cols-1 md:grid-cols-2 gap-6">
        <div>
          <label htmlFor="external_key" className="block text-sm font-medium text-gray-700 dark:text-gray-300 mb-2">
            Asset ID
          </label>
          <input
            type="text"
            id="external_key"
            value={formData.external_key}
            onChange={(e) => handleChange('external_key', e.target.value)}
            disabled={loading || mode === 'edit'}
            className={`block w-full px-3 py-2 border rounded-lg ${
              fieldErrors.external_key
                ? 'border-red-500 focus:ring-red-500'
                : 'border-gray-300 dark:border-gray-600 focus:ring-blue-500'
            } bg-white dark:bg-gray-800 text-gray-900 dark:text-white focus:outline-none focus:ring-2 disabled:opacity-50 disabled:cursor-not-allowed`}
            placeholder="Leave blank to auto-generate"
          />
          {/* Show hint when field is empty */}
          {!formData.external_key.trim() && mode === 'create' && (
            <p className="mt-1 text-sm text-gray-500 dark:text-gray-400">
              Will be auto-generated as ASSET-XXXX
            </p>
          )}
          {fieldErrors.external_key && (
            <p className="mt-1 text-sm text-red-600 dark:text-red-400">{fieldErrors.external_key}</p>
          )}
        </div>

        <div>
          <label htmlFor="name" className="block text-sm font-medium text-gray-700 dark:text-gray-300 mb-2">
            Name <span className="text-red-500">*</span>
          </label>
          <input
            type="text"
            id="name"
            value={formData.name}
            onChange={(e) => handleChange('name', e.target.value)}
            disabled={loading}
            className={`block w-full px-3 py-2 border rounded-lg ${
              fieldErrors.name
                ? 'border-red-500 focus:ring-red-500'
                : 'border-gray-300 dark:border-gray-600 focus:ring-blue-500'
            } bg-white dark:bg-gray-800 text-gray-900 dark:text-white focus:outline-none focus:ring-2 disabled:opacity-50`}
            placeholder="e.g., Engineering Laptop"
          />
          {fieldErrors.name && <p className="mt-1 text-sm text-red-600 dark:text-red-400">{fieldErrors.name}</p>}
        </div>
      </div>

      <div>
        <label htmlFor="description" className="block text-sm font-medium text-gray-700 dark:text-gray-300 mb-2">
          Description
        </label>
        <textarea
          id="description"
          value={formData.description}
          onChange={(e) => handleChange('description', e.target.value)}
          disabled={loading}
          rows={3}
          className="block w-full px-3 py-2 border border-gray-300 dark:border-gray-600 rounded-lg bg-white dark:bg-gray-800 text-gray-900 dark:text-white focus:outline-none focus:ring-2 focus:ring-blue-500 disabled:opacity-50"
          placeholder="Optional description..."
        />
      </div>

      <div className="flex items-center">
        <input
          type="checkbox"
          id="is_active"
          checked={formData.is_active}
          onChange={(e) => handleChange('is_active', e.target.checked)}
          disabled={loading}
          className="h-4 w-4 text-blue-600 border-gray-300 dark:border-gray-600 rounded focus:ring-blue-500 disabled:opacity-50"
        />
        <label htmlFor="is_active" className="ml-2 text-sm font-medium text-gray-700 dark:text-gray-300">
          Active
        </label>
        <input
          type="checkbox"
          id="person"
          checked={formData.person}
          onChange={(e) => handleChange('person', e.target.checked)}
          disabled={loading}
          className="ml-6 h-4 w-4 text-blue-600 border-gray-300 dark:border-gray-600 rounded focus:ring-blue-500 disabled:opacity-50"
        />
        <label htmlFor="person" className="ml-2 text-sm font-medium text-gray-700 dark:text-gray-300">
          Person
        </label>
      </div>

      <div className="grid grid-cols-1 md:grid-cols-2 gap-6">
        <div>
          <label htmlFor="valid_from" className="block text-sm font-medium text-gray-700 dark:text-gray-300 mb-2">
            Valid From
          </label>
          <input
            type="date"
            id="valid_from"
            value={formData.valid_from}
            onChange={(e) => handleChange('valid_from', e.target.value)}
            disabled={loading}
            className="block w-full px-3 py-2 border border-gray-300 dark:border-gray-600 rounded-lg bg-white dark:bg-gray-800 text-gray-900 dark:text-white focus:outline-none focus:ring-2 focus:ring-blue-500 disabled:opacity-50"
          />
        </div>

        <div>
          <label htmlFor="valid_to" className="block text-sm font-medium text-gray-700 dark:text-gray-300 mb-2">
            Valid To
          </label>
          <input
            type="date"
            id="valid_to"
            value={formData.valid_to}
            onChange={(e) => handleChange('valid_to', e.target.value)}
            disabled={loading}
            className={`block w-full px-3 py-2 border rounded-lg ${
              fieldErrors.valid_to
                ? 'border-red-500 focus:ring-red-500'
                : 'border-gray-300 dark:border-gray-600 focus:ring-blue-500'
            } bg-white dark:bg-gray-800 text-gray-900 dark:text-white focus:outline-none focus:ring-2 disabled:opacity-50`}
          />
          {fieldErrors.valid_to && (
            <p className="mt-1 text-sm text-red-600 dark:text-red-400">{fieldErrors.valid_to}</p>
          )}
        </div>
      </div>

      {/* RFID Tags Section */}
      <div className="border-t border-gray-200 dark:border-gray-700 pt-6">
        <div className="flex items-center justify-between mb-4">
          <label className="block text-sm font-medium text-gray-700 dark:text-gray-300">
            RFID Tags
          </label>
          <div className="flex items-center gap-2">
            {isConnected && (
              <button
                type="button"
                onMouseDown={(e) => {
                  // Prevent blur from firing before click - keeps focus in tag input
                  if (focusedTagIndex !== null) {
                    e.preventDefault();
                  }
                }}
                onClick={isScanning ? handleStopScan : handleStartScan}
                disabled={loading || (!isScanning && focusedTagIndex === null)}
                className={`flex items-center gap-1 px-3 py-1.5 text-sm font-medium rounded-lg transition-colors disabled:opacity-50 ${
                  isScanning
                    ? 'text-red-600 hover:text-red-700 dark:text-red-400 hover:bg-red-50 dark:hover:bg-red-900/20'
                    : focusedTagIndex !== null
                      ? 'text-green-600 hover:text-green-700 dark:text-green-400 hover:bg-green-50 dark:hover:bg-green-900/20'
                      : 'text-gray-400 dark:text-gray-500 cursor-not-allowed'
                }`}
                title={focusedTagIndex === null && !isScanning ? 'Click in a tag field first' : undefined}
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
              onClick={() => {
                const newIndex = tagInputs.length;
                setTagInputs([...tagInputs, { type: 'rfid', value: '' }]);
                setAutoFocusIndex(newIndex);
              }}
              disabled={loading}
              className="flex items-center gap-1 px-3 py-1.5 text-sm font-medium text-blue-600 hover:text-blue-700 dark:text-blue-400 dark:hover:text-blue-300 hover:bg-blue-50 dark:hover:bg-blue-900/20 rounded-lg transition-colors disabled:opacity-50"
            >
              <Plus className="w-4 h-4" />
              Add Tag
            </button>
          </div>
        </div>

        {/* Scanning feedback */}
        {isScanning && (
          <div className="flex items-center gap-2 mb-4 p-3 bg-blue-50 dark:bg-blue-900/20 rounded-lg">
            <Loader2 className="w-4 h-4 animate-spin text-blue-600 dark:text-blue-400" />
            <span className="text-sm text-blue-600 dark:text-blue-400">
              Scanning barcode... Point at tag barcode
            </span>
          </div>
        )}

        {tagInputs.length === 0 ? (
          <p className="text-sm text-gray-500 dark:text-gray-400 italic">
            No RFID tags linked. Click &quot;Add Tag&quot; to associate RFID tag IDs.
          </p>
        ) : (
          <div className="space-y-3">
            {tagInputs.map((tagInput, index) => (
              <TagInputRow
                key={tagInput.id ?? `new-${index}`}
                type={tagInput.type}
                value={tagInput.value}
                readOnly={tagInput.id !== undefined}
                autoFocus={index === autoFocusIndex}
                onFocus={() => {
                  setFocusedTagIndex(index);
                  setAutoFocusIndex(null); // Clear after focus fires
                }}
                onBlur={() => handleTagBlur(index)}
                isFocused={focusedTagIndex === index}
                onTypeChange={(type) => {
                  const updated = [...tagInputs];
                  updated[index] = { ...updated[index], type };
                  setTagInputs(updated);
                }}
                onValueChange={(value) => {
                  setTagInputs((prev) =>
                    prev.map((t, i) => (i === index ? { ...t, value, conflict: undefined } : t)),
                  );
                }}
                onRemove={() => {
                  setTagInputs(tagInputs.filter((_, i) => i !== index));
                }}
                disabled={loading}
                error={tagInput.conflict}
              />
            ))}
          </div>
        )}
      </div>

      <div className="flex justify-end gap-3 pt-4 border-t border-gray-200 dark:border-gray-700">
        <button
          type="button"
          onClick={onCancel}
          disabled={loading}
          className="px-4 py-2 text-sm font-medium text-gray-700 dark:text-gray-300 bg-white dark:bg-gray-800 border border-gray-300 dark:border-gray-600 rounded-lg hover:bg-gray-50 dark:hover:bg-gray-700 focus:outline-none focus:ring-2 focus:ring-blue-500 disabled:opacity-50 transition-colors"
        >
          Cancel
        </button>
        <button
          type="submit"
          disabled={loading || tagInputs.some((t) => t.conflict)}
          className="px-4 py-2 text-sm font-medium text-white bg-blue-600 dark:bg-blue-500 rounded-lg hover:bg-blue-700 dark:hover:bg-blue-600 focus:outline-none focus:ring-2 focus:ring-blue-500 disabled:opacity-50 transition-colors"
        >
          {loading ? 'Saving...' : mode === 'create' ? 'Create Asset' : 'Update Asset'}
        </button>
      </div>

    </form>
  );
}
