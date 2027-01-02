import type { ReactNode } from "react";
import { useEntitlement } from "@/hooks/entitlement/useEntitlement";
import CapabilityUpsell from "@/components/capability/CapabilityUpsell";
import { getAppConfig } from "@/lib/appConfig";

/**
 * Gates the notifications surfaces on the org's paid entitlement.
 *
 * This is the paid/lapsed entitlement check (`useEntitlement().isLocked`), not
 * a capability grant — there is no `notifications` capability in the registry.
 * It renders in the capability upsell card style by product decision. With no
 * CAPABILITY_UPSELL_COPY entry the card shows the heading and contact line
 * only, which is intended: that copy is owned elsewhere.
 *
 * Where the backend cannot send alerts, nobody can use these screens, so it
 * says that instead of the upsell.
 */
export function NotificationsGate({ children }: { children: ReactNode }) {
  const { isLocked } = useEntitlement();
  if (!getAppConfig().notificationsEnabled)
    return (
      <p
        className="mt-8 text-center text-sm text-gray-600 dark:text-gray-400"
        data-testid="notifications-unavailable"
      >
        Notifications aren&apos;t available yet.
      </p>
    );
  if (isLocked)
    return (
      <CapabilityUpsell capability="notifications" label="Notifications" />
    );
  return <>{children}</>;
}
