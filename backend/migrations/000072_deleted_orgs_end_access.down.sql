-- Down: restore the column comment. The access that was ended stays ended: the
-- orgs are still deleted, and rows changed since cannot be told apart.

SET search_path = trakrf, public;

COMMENT ON COLUMN org_users.deleted_at IS
    'Reserved/unused. Membership removal is a hard delete (see Storage.RemoveMember) for unambiguous access revocation. Membership history, if needed, will come from a separate append-only access audit log rather than soft-deleting this row.';
