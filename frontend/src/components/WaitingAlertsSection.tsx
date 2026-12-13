/**
 * WaitingAlertsSection — superadmin view of alerts waiting on a provider.
 *
 * When an email or SMS provider refuses our own account (bad key, unverified
 * domain, quota), alerts wait and retry instead of failing. This lists how many
 * wait per org and lets a superadmin stop them, for one org or all. A stopped
 * alert is kept as failed and is never sent. The backend allows this for
 * superadmins only.
 */

import { useCallback, useEffect, useState } from 'react';
import { ConfirmModal } from '@/components/shared';
import { orgsApi } from '@/lib/api/orgs';
import { extractErrorMessage } from '@/lib/asset/helpers';
import type { WaitingAlertsOrg } from '@/types/org';

/** null: no confirmation open. 'all': every org. Otherwise one org. */
type StopTarget = null | 'all' | WaitingAlertsOrg;

function alerts(n: number): string {
  return `${n} ${n === 1 ? 'alert' : 'alerts'}`;
}

function formatSince(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '—';
  return d.toLocaleString(undefined, {
    month: 'short',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
  });
}

export default function WaitingAlertsSection() {
  const [waiting, setWaiting] = useState<WaitingAlertsOrg[]>([]);
  const [isLoading, setIsLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [target, setTarget] = useState<StopTarget>(null);
  const [pending, setPending] = useState(false);

  const load = useCallback(async () => {
    try {
      const res = await orgsApi.listWaitingAlerts();
      setWaiting(res.data.data ?? []);
    } catch (err: unknown) {
      setError(extractErrorMessage(err, 'Failed to load waiting alerts'));
    } finally {
      setIsLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const total = waiting.reduce((sum, o) => sum + o.count, 0);

  const confirmStop = async () => {
    if (!target) return;
    setPending(true);
    setError(null);
    setNotice(null);
    try {
      const res =
        target === 'all'
          ? await orgsApi.stopAllWaitingAlerts()
          : await orgsApi.stopWaitingAlerts(target.org_id);
      setNotice(`Stopped ${alerts(res.data.data.stopped)}.`);
      await load();
    } catch (err: unknown) {
      setError(extractErrorMessage(err, 'Failed to stop waiting alerts'));
    } finally {
      setPending(false);
      setTarget(null);
    }
  };

  const confirmMessage =
    target === 'all'
      ? `Stop all ${alerts(total)} waiting in ${waiting.length} ${waiting.length === 1 ? 'organization' : 'organizations'}? They will be marked failed and never sent.`
      : target
        ? `Stop ${alerts(target.count)} waiting for ${target.org_name}? They will be marked failed and never sent.`
        : '';

  return (
    <section aria-labelledby="waiting-alerts-heading" className="mb-8">
      <div className="flex items-center justify-between mb-3">
        <h2 id="waiting-alerts-heading" className="text-lg font-semibold text-white">
          Alerts waiting on a provider
        </h2>
        {waiting.length > 0 && (
          <button
            type="button"
            onClick={() => setTarget('all')}
            className="px-3 py-1.5 text-sm bg-red-600 text-white rounded hover:bg-red-700 transition-colors"
          >
            Stop all
          </button>
        )}
      </div>

      {error && (
        <div role="alert" className="bg-red-900/20 border border-red-800 rounded-lg p-3 mb-3">
          <p className="text-red-400 text-sm">{error}</p>
        </div>
      )}
      {notice && <p className="text-green-400 text-sm mb-3">{notice}</p>}

      {isLoading ? (
        <p className="text-gray-400 text-sm">Loading waiting alerts…</p>
      ) : waiting.length === 0 ? (
        <p className="text-gray-400 text-sm">No alerts are waiting.</p>
      ) : (
        <div className="overflow-x-auto rounded-lg border border-gray-700">
          <table className="w-full text-sm text-left text-gray-300">
            <thead className="text-xs uppercase text-gray-400 bg-gray-800">
              <tr>
                <th scope="col" className="px-4 py-3">Organization</th>
                <th scope="col" className="px-4 py-3 text-right">Waiting</th>
                <th scope="col" className="px-4 py-3">Oldest since</th>
                <th scope="col" className="px-4 py-3">
                  <span className="sr-only">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {waiting.map((org) => (
                <tr key={org.org_id} className="border-t border-gray-700">
                  <td className="px-4 py-3 font-medium">{org.org_name}</td>
                  <td className="px-4 py-3 text-right">{org.count}</td>
                  <td className="px-4 py-3">{formatSince(org.oldest_waiting_since)}</td>
                  <td className="px-4 py-3 text-right">
                    <button
                      type="button"
                      onClick={() => setTarget(org)}
                      aria-label={`Stop waiting alerts for ${org.org_name}`}
                      className="px-3 py-1 text-sm text-red-400 border border-red-800 rounded hover:bg-red-900/30 transition-colors"
                    >
                      Stop
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      <ConfirmModal
        isOpen={target !== null}
        title="Stop waiting alerts?"
        message={confirmMessage}
        confirmText="Stop alerts"
        pending={pending}
        pendingText="Stopping…"
        onConfirm={() => void confirmStop()}
        onCancel={() => setTarget(null)}
      />
    </section>
  );
}
