SET search_path = trakrf, public;

ALTER TABLE org_invitations DROP CONSTRAINT org_invitations_email_lowercase;
ALTER TABLE users DROP CONSTRAINT users_email_lowercase;
