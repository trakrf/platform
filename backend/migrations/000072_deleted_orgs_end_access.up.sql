-- Deleting an org now ends its members' access in the same transaction
-- (storage.SoftDeleteOrganizationWithMangle). This does the same for orgs that
-- were deleted before, with each org's own deleted_at.

SET search_path = trakrf, public;

UPDATE org_users ou
    SET deleted_at = o.deleted_at
    FROM organizations o
    WHERE o.id = ou.org_id AND o.deleted_at IS NOT NULL AND ou.deleted_at IS NULL;

UPDATE api_keys k
    SET revoked_at = o.deleted_at
    FROM organizations o
    WHERE o.id = k.org_id AND o.deleted_at IS NOT NULL AND k.revoked_at IS NULL;

UPDATE refresh_tokens t
    SET revoked_at = o.deleted_at
    FROM organizations o
    WHERE o.id = t.org_id AND o.deleted_at IS NOT NULL AND t.revoked_at IS NULL;

UPDATE org_invitations i
    SET cancelled_at = o.deleted_at
    FROM organizations o
    WHERE o.id = i.org_id AND o.deleted_at IS NOT NULL
      AND i.cancelled_at IS NULL AND i.accepted_at IS NULL;

COMMENT ON COLUMN org_users.deleted_at IS
    'Set only when the org itself is deleted, to the org''s own deleted_at, so restoring the org can restore exactly these memberships. Removing one member is a hard delete (see Storage.RemoveMember).';
