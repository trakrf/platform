-- Email lookups match exactly, so a mixed-case stored address (an invite typed
-- as SHARTER@...) could never log in or reset its password with the lowercase
-- address the user actually types. Writes now go through lower(); the CHECKs
-- make any write path that forgets fail loudly instead of locking a user out.
SET search_path = trakrf, public;

UPDATE users SET email = lower(email) WHERE email <> lower(email);
UPDATE org_invitations SET email = lower(email) WHERE email <> lower(email);

ALTER TABLE users ADD CONSTRAINT users_email_lowercase CHECK (email = lower(email));
ALTER TABLE org_invitations ADD CONSTRAINT org_invitations_email_lowercase CHECK (email = lower(email));
