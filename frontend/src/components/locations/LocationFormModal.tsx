import React, { useState } from 'react';
import { X } from 'lucide-react';
import toast from 'react-hot-toast';
import { useQueryClient } from '@tanstack/react-query';
import type { Location, CreateLocationRequest, UpdateLocationRequest, TagInput } from '@/types/locations';
import { LocationForm } from './LocationForm';
import { locationsApi } from '@/lib/api/locations';
import { normalizeLocation } from '@/lib/location/normalize';
import { useLocationStore } from '@/stores/locations/locationStore';
import { useEscapeToClose } from '@/hooks/useEscapeToClose';
import { tellSentBeforeChange } from '@/lib/auth/sentBeforeChange';
import { isSessionChange, SENT_BEFORE_CHANGE } from '@/lib/auth/tokenOrg';

interface LocationFormModalProps {
  isOpen: boolean;
  mode: 'create' | 'edit';
  location?: Location;
  parentLocationId?: number | null;
  onClose: () => void;
}

// TRA-817: outer gate returns null when closed so the stateful body unmounts
// each cycle. Keeps the TRA-813 tag-diff baseline (`location.tags`) tied to
// the current open's prop instead of any state that could survive across
// open/close cycles when a parent keeps the modal mounted.
export function LocationFormModal(props: LocationFormModalProps) {
  if (!props.isOpen) {
    return null;
  }
  return <LocationFormModalBody {...props} />;
}

function LocationFormModalBody({ isOpen, mode, location, parentLocationId, onClose }: LocationFormModalProps) {
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const addLocation = useLocationStore((state) => state.addLocation);
  const updateLocation = useLocationStore((state) => state.updateLocation);
  const queryClient = useQueryClient();

  useEscapeToClose(isOpen, onClose, loading);

  const handleSubmit = async (data: CreateLocationRequest | UpdateLocationRequest) => {
    setLoading(true);
    setError(null);
    let written = false;

    try {
      if (mode === 'create') {
        // Tags must be added separately after creation
        const newTags = (data as CreateLocationRequest & { tags?: TagInput[] }).tags || [];
        const { tags: _, ...createData } = data as CreateLocationRequest & { tags?: TagInput[] };

        const response = await locationsApi.create(createData as CreateLocationRequest);
        written = true;

        const raw = response.data?.data;
        if (!raw || typeof raw !== 'object') {
          throw new Error('Invalid response from server. Location API may not be available.');
        }
        const normalized = normalizeLocation(raw);
        if (!normalized.id) {
          throw new Error('Invalid response from server. Location API may not be available.');
        }

        const newLocationId = normalized.id;
        const validTags = newTags.filter(t => t.value.trim() !== '');
        for (const tag of validTags) {
          try {
            await locationsApi.addTag(newLocationId, {
              tag_type: tag.type,
              value: tag.value,
            });
          } catch (tagErr) {
            if (isSessionChange(tagErr)) throw tagErr;
            console.error('Failed to add tag:', tagErr);
          }
        }

        if (validTags.length > 0) {
          const freshResponse = await locationsApi.get(newLocationId);
          if (freshResponse.data?.data) {
            addLocation(normalizeLocation(freshResponse.data.data));
          } else {
            addLocation(normalized);
          }
        } else {
          addLocation(normalized);
        }

        toast.success(`Location "${normalized.external_key}" created successfully`);
      } else if (mode === 'edit' && location) {
        // New tags (without id) need to be added after update
        const allTags = (data as UpdateLocationRequest & { tags?: TagInput[] }).tags || [];
        const newTags = allTags.filter(t => !t.id);

        // TRA-813: diff original tag IDs against surviving (id-bearing) tags
        // to detect removals. The submit path previously only fired POSTs for
        // new tags, so a removed read-only row silently dropped from the UI
        // without a DELETE.
        const originalTags = location.tags || [];
        const survivingIds = new Set(
          allTags.filter(t => t.id != null).map(t => t.id as number),
        );
        const removedTagIds = originalTags
          .map(t => t.id)
          .filter(id => !survivingIds.has(id));

        // Backend doesn't support tags in update request
        const { tags: _, ...updateData } = data as UpdateLocationRequest & { tags?: TagInput[] };

        const response = await locationsApi.update(location.id, updateData);
        written = true;

        const raw = response.data?.data;
        if (!raw || typeof raw !== 'object') {
          throw new Error('Invalid response from server. Location API may not be available.');
        }
        const normalized = normalizeLocation(raw);
        if (!normalized.id) {
          throw new Error('Invalid response from server. Location API may not be available.');
        }

        for (const tagId of removedTagIds) {
          try {
            await locationsApi.removeTag(location.id, tagId);
          } catch (tagErr: any) {
            if (isSessionChange(tagErr)) throw tagErr;
            console.error('Failed to remove tag:', tagErr);
            toast.error(`Failed to remove tag: ${tagErr.message || 'Unknown error'}`);
          }
        }

        for (const tag of newTags) {
          try {
            await locationsApi.addTag(location.id, {
              tag_type: tag.type,
              value: tag.value,
            });
          } catch (tagErr) {
            if (isSessionChange(tagErr)) throw tagErr;
            console.error('Failed to add tag:', tagErr);
          }
        }

        const freshResponse = await locationsApi.get(location.id);
        if (freshResponse.data?.data) {
          updateLocation(location.id, normalizeLocation(freshResponse.data.data));
        } else {
          updateLocation(location.id, normalized);
        }

        toast.success(`Location "${normalized.external_key}" updated successfully`);
      }

      // TRA-824: this modal calls locationsApi directly instead of going
      // through useLocationMutations, so TanStack's ['locations'] cache is
      // not invalidated automatically. Invalidate here so other screens
      // (Inventory, Reports) refetch on next mount rather than serving
      // stale list data until a hard refresh.
      queryClient.invalidateQueries({ queryKey: ['locations'] });

      onClose();
    } catch (err: any) {
      const apiError = err.response?.data?.error?.detail;

      if (written && isSessionChange(err)) {
        // What was saved is saved: "try again" would do it twice.
        tellSentBeforeChange();
        setError(SENT_BEFORE_CHANGE);
      } else if (err.code === 'ERR_NETWORK' || err.message?.includes('Network Error')) {
        setError('Cannot connect to server. Please check your connection and try again.');
      } else if (err.response?.status === 404) {
        setError('Location API endpoint not found. The backend may not be running.');
      } else if (err.response?.status === 409) {
        setError(apiError || 'A tag on this location is already attached elsewhere.');
      } else if (err.response?.status >= 500) {
        setError(apiError || 'Server error. Please try again later.');
      } else if (err.response?.status >= 400) {
        setError(apiError || err.message || 'Invalid request. Please check your input.');
      } else {
        setError(err.message || 'An error occurred. Please try again.');
      }
    } finally {
      setLoading(false);
    }
  };

  const handleBackdropClick = (e: React.MouseEvent) => {
    if (e.target === e.currentTarget && !loading) {
      onClose();
    }
  };

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black bg-opacity-50 p-4"
      onClick={handleBackdropClick}
    >
      <div className="relative w-full max-w-2xl bg-white dark:bg-gray-900 rounded-lg shadow-xl max-h-[90vh] overflow-y-auto">
        <div className="sticky top-0 bg-white dark:bg-gray-900 border-b border-gray-200 dark:border-gray-700 px-6 py-4 flex items-center justify-between z-10">
          <h2 className="text-xl font-semibold text-gray-900 dark:text-white">
            {mode === 'create' ? 'Create New Location' : `Edit Location: ${location?.external_key}`}
          </h2>
          <button
            onClick={onClose}
            disabled={loading}
            className="p-2 text-gray-500 hover:text-gray-700 dark:text-gray-400 dark:hover:text-gray-200 hover:bg-gray-100 dark:hover:bg-gray-800 rounded-lg transition-colors disabled:opacity-50"
            aria-label="Close modal"
          >
            <X className="h-5 w-5" />
          </button>
        </div>

        <div className="px-6 py-6">
          <LocationForm
            mode={mode}
            location={location}
            parentLocationId={parentLocationId}
            onSubmit={handleSubmit}
            onCancel={onClose}
            loading={loading}
            error={error}
          />
        </div>
      </div>
    </div>
  );
}
