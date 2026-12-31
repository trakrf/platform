-- When the user last set a password. A session token issued before this moment
-- can no longer be exchanged for a new one (storage.CreateRefreshToken).
-- NULL means no password change since this column was added.
ALTER TABLE trakrf.users
    ADD COLUMN IF NOT EXISTS password_changed_at TIMESTAMPTZ;

COMMENT ON COLUMN trakrf.users.password_changed_at IS
    'When the user last set a password. Session tokens issued earlier cannot start a new session. NULL: not since the column was added.';
