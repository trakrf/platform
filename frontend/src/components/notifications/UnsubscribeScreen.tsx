import { useEffect, useRef, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { ConfirmModal } from '@/components/shared';
import { unsubscribeApi, type UnsubscribeScope } from '@/lib/api/unsubscribe';
import { NotificationsDialog } from './NotificationsDialog';

const BUTTON_BASE =
  'px-2.5 py-1 text-xs sm:text-sm font-medium rounded-lg border transition-colors disabled:opacity-50 disabled:cursor-not-allowed';
const OFF_BUTTON = `${BUTTON_BASE} text-red-700 bg-red-50 hover:bg-red-100 border-red-200 dark:text-red-400 dark:bg-red-900/20 dark:hover:bg-red-900/40 dark:border-red-800`;
const ON_BUTTON = `${BUTTON_BASE} text-blue-700 bg-blue-50 hover:bg-blue-100 border-blue-200 dark:text-blue-400 dark:bg-blue-900/20 dark:hover:bg-blue-900/40 dark:border-blue-800`;

function tokenFromHash() {
  return new URLSearchParams(window.location.hash.split('?')[1] ?? '').get('token') ?? '';
}

function hasStatus(error: unknown, status: number) {
  return (error as { response?: { status?: number } } | null)?.response?.status === status;
}

interface RowProps {
  testId: string;
  label: string;
  detail?: string;
  off: boolean;
  busy: boolean;
  /** Omit when this row cannot be changed on its own. */
  onToggle?: () => void;
}

function Row({ testId, label, detail, off, busy, onToggle }: RowProps) {
  return (
    <li data-testid={testId} className="flex flex-col sm:flex-row sm:items-center gap-2 sm:gap-3 px-3 py-2.5">
      <div className="flex-1 min-w-0">
        <div className="flex items-center gap-2 flex-wrap">
          <span className="text-sm font-medium text-gray-900 dark:text-gray-100 break-words min-w-0">{label}</span>
          {off && (
            <span className="inline-flex items-center px-2 py-0.5 rounded-full text-xs font-medium border bg-gray-50 text-gray-700 border-gray-200 dark:bg-gray-900/20 dark:text-gray-400 dark:border-gray-800">
              Off
            </span>
          )}
        </div>
        {detail && <p className="text-xs text-gray-500 dark:text-gray-400">{detail}</p>}
      </div>
      {onToggle && (
        <button
          type="button"
          disabled={busy}
          onClick={onToggle}
          aria-label={`${off ? 'Turn back on' : 'Switch off'}: ${label}`}
          className={`self-start sm:self-auto ${off ? ON_BUTTON : OFF_BUTTON}`}
        >
          {off ? 'Turn back on' : 'Switch off'}
        </button>
      )}
    </li>
  );
}

/**
 * Where the link in an alert email leads. It needs no login, so it shows only
 * this person's own alerts, never the asset's other subscribers. Opening it
 * changes nothing: mail scanners open links too.
 */
export default function UnsubscribeScreen() {
  const [token, setToken] = useState(tokenFromHash);
  const [confirming, setConfirming] = useState<UnsubscribeScope | null>(null);
  const queryClient = useQueryClient();
  const queryKey = ['unsubscribe', token];

  const { data, error, refetch, isFetching } = useQuery({
    queryKey,
    queryFn: async () => (await unsubscribeApi.get(token)).data.data,
    enabled: token !== '',
    retry: false,
  });
  const change = useMutation({
    mutationFn: async ({ scope, off }: { scope: UnsubscribeScope; off: boolean }) =>
      (await unsubscribeApi.set(token, scope, off)).data.data,
    onSuccess: (next) => queryClient.setQueryData(queryKey, next),
    onSettled: () => setConfirming(null),
  });
  const { reset } = change;

  // A second email's link can be opened in the same tab.
  useEffect(() => {
    const follow = () => {
      setToken(tokenFromHash());
      setConfirming(null);
      reset();
    };
    window.addEventListener('hashchange', follow);
    return () => window.removeEventListener('hashchange', follow);
  }, [reset]);

  const isConfirming = confirming !== null;
  const confirmRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!isConfirming) return;
    const opener = document.activeElement as HTMLElement | null;
    confirmRef.current?.querySelector<HTMLElement>('button:last-of-type')?.focus();
    return () => opener?.focus();
  }, [isConfirming]);

  // The email can be deleted after the page loads, so a change can be refused too.
  const invalid = token === '' || hasStatus(error, 404) || hasStatus(change.error, 404);
  if (!data || invalid) {
    return (
      <NotificationsDialog testId="unsubscribe-page">
        {invalid ? (
          <p role="alert" className="py-2 text-sm text-gray-700 dark:text-gray-300">
            This link is not valid. Open the link from your most recent alert email, or ask the
            organization that sent it to stop your alerts.
          </p>
        ) : error && !isFetching ? (
          <div className="py-2 space-y-3">
            <p role="alert" className="text-sm text-red-600 dark:text-red-400">
              Your alert settings could not be loaded.
            </p>
            <button type="button" onClick={() => refetch()} className={ON_BUTTON}>
              Try again
            </button>
          </div>
        ) : (
          <p className="py-2 text-sm text-gray-500 dark:text-gray-400">Loading your alerts…</p>
        )}
      </NotificationsDialog>
    );
  }

  const { asset_name: asset, organization_name: org } = data;
  const orgOff = data.organization_unsubscribed;
  const toggle = (scope: UnsubscribeScope, off: boolean) => {
    change.reset();
    if (off) change.mutate({ scope, off: false });
    else setConfirming(scope);
  };

  return (
    <>
      <NotificationsDialog subtitle={`${asset} · ${org}`} testId="unsubscribe-page" covered={isConfirming}>
        <p className="mb-3 text-sm text-gray-600 dark:text-gray-400">Alert emails to {data.email}</p>
        <ul className="border border-gray-200 dark:border-gray-700 rounded-lg divide-y divide-gray-200 dark:divide-gray-700">
          <Row
            testId="unsubscribe-asset"
            label={`Email alerts for ${asset}`}
            detail={orgOff ? `Off because all alert emails from ${org} are off` : undefined}
            off={orgOff || data.asset_unsubscribed}
            busy={change.isPending}
            onToggle={orgOff ? undefined : () => toggle('asset', data.asset_unsubscribed)}
          />
          <Row
            testId="unsubscribe-organization"
            label={`All alert emails from ${org}`}
            off={orgOff}
            busy={change.isPending}
            onToggle={() => toggle('organization', orgOff)}
          />
        </ul>
        <p role="status" className="mt-3 text-sm text-gray-700 dark:text-gray-300">
          {change.isSuccess && (change.variables.off ? 'Alerts switched off' : 'Alerts turned back on')}
        </p>
        {change.isError && (
          <p role="alert" className="text-sm text-red-600 dark:text-red-400">
            {hasStatus(change.error, 429)
              ? 'Too many changes in a short time. Wait a minute, then try again.'
              : 'We could not confirm that change. Please try again.'}
          </p>
        )}
      </NotificationsDialog>

      {/* ConfirmModal is z-50; lift it above the z-[60] dialog. */}
      <div ref={confirmRef} className="relative z-[70]">
        <ConfirmModal
          isOpen={isConfirming}
          title="Switch off alerts"
          message={`You will stop receiving ${
            confirming === 'asset' ? `email alerts for ${asset}` : `all alert emails from ${org}`
          }. You can turn this back on later.`}
          confirmText="Switch off"
          pending={change.isPending}
          onConfirm={() => confirming && change.mutate({ scope: confirming, off: true })}
          onCancel={() => setConfirming(null)}
        />
      </div>
    </>
  );
}
