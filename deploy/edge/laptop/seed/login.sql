-- One login on the demo org. seed.sh runs this once per line of the box's
-- logins file.
--
-- psql variables: org_slug, email, name, role (viewer|operator|manager|admin),
-- superadmin (true|false; a superadmin on an offline demo box reaches only
-- this box's own data), hash (bcrypt), reset (true when the password is new).
--
-- Keyed on email. An existing login keeps its password, which its user may have
-- changed in the app, unless this is a reset: re-running seed.sh after deleting
-- that login's line from the passwords file. A reset also ends the login's
-- sessions and reset links, as a password change does.

BEGIN;

INSERT INTO trakrf.users (email, name, password_hash, last_org_id, is_superadmin)
SELECT :'email', :'name', :'hash', id, :'superadmin'::boolean
  FROM trakrf.organizations WHERE identifier = :'org_slug'
ON CONFLICT (email) DO UPDATE SET password_hash = CASE WHEN :'reset'::boolean THEN EXCLUDED.password_hash
                                                       ELSE users.password_hash END,
                                  name = EXCLUDED.name,
                                  last_org_id = EXCLUDED.last_org_id,
                                  is_superadmin = EXCLUDED.is_superadmin;

INSERT INTO trakrf.org_users (org_id, user_id, role, status)
SELECT o.id, u.id, :'role', 'active'
  FROM trakrf.organizations o, trakrf.users u
 WHERE o.identifier = :'org_slug' AND u.email = :'email'
ON CONFLICT (org_id, user_id) DO UPDATE SET role = EXCLUDED.role, status = 'active';

\if :reset
UPDATE trakrf.users SET password_changed_at = GREATEST(clock_timestamp(), password_changed_at + INTERVAL '1 microsecond') WHERE email = :'email';
UPDATE trakrf.refresh_tokens SET revoked_at = NOW()
 WHERE user_id = (SELECT id FROM trakrf.users WHERE email = :'email') AND revoked_at IS NULL;
DELETE FROM trakrf.password_reset_tokens
 WHERE user_id = (SELECT id FROM trakrf.users WHERE email = :'email');
\endif

COMMIT;
