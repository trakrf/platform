-- MQTT broker logins (ADR 0029): the logins an org's devices use on the broker,
-- and the topics a login may use beyond its org-wide rule.
--
-- A login's scope is `org` or `part`. An `org` login is the org's own `<slug>`
-- login, or a `<slug>.<name>` one standing in for it while its password is
-- changed; it gets `readwrite <slug>/#`, which the export function derives from
-- the org's slug, so the rule cannot be missing or point at another slug. A
-- `part` login is always `<slug>.<name>` and gets only its stored rules.
--
-- The CHECKs match what the broker's login sync accepts, so a stored row is
-- never one the sync drops. Whether a username belongs to its org is checked by
-- the writer and again by the export function.
SET search_path = trakrf, public;

CREATE TABLE mqtt_logins (
    id            BIGINT      PRIMARY KEY,
    org_id        BIGINT      NOT NULL REFERENCES organizations(id),
    username      TEXT        NOT NULL CHECK (username ~ '^[a-z0-9]([a-z0-9._-]*[a-z0-9_-])?$'),
    scope         TEXT        NOT NULL CHECK (scope IN ('org', 'part')),
    -- Mosquitto's PBKDF2-SHA512 format at 101 rounds: a 12-byte salt and a
    -- 64-byte key, in padded base64.
    password_hash TEXT        NOT NULL CHECK (password_hash ~ '^\$7\$101\$[A-Za-z0-9+/]{16}\$[A-Za-z0-9+/]{86}==$'),
    created_at    TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    deleted_at    TIMESTAMPTZ,
    CONSTRAINT mqtt_logins_part_is_dotted CHECK (scope = 'org' OR strpos(username, '.') > 0),
    -- Target of the rules' (org_id, login_id) foreign key, which keeps a rule
    -- and its login in the same org.
    UNIQUE (org_id, id)
);

-- The broker has one namespace, so a live username is unique across orgs.
CREATE UNIQUE INDEX idx_mqtt_logins_username ON mqtt_logins(username) WHERE deleted_at IS NULL;

CREATE TRIGGER generate_mqtt_login_id_trigger
    BEFORE INSERT ON mqtt_logins
    FOR EACH ROW
    EXECUTE FUNCTION trakrf.generate_obfuscated_id();

CREATE TABLE mqtt_login_rules (
    org_id   BIGINT NOT NULL,
    login_id BIGINT NOT NULL,
    access   TEXT   NOT NULL CHECK (access IN ('read', 'write', 'readwrite')),
    -- Printable, no space at either end, and `+` or `#` only as a whole level,
    -- `#` only last.
    topic    TEXT   NOT NULL CHECK (topic ~ '^[!-~]([ -~]*[!-~])?$'
                                    AND topic ~ '^([^+#/]*|\+)(/([^+#/]*|\+))*(/#)?$'),
    PRIMARY KEY (login_id, topic),
    FOREIGN KEY (org_id, login_id) REFERENCES mqtt_logins(org_id, id) ON DELETE CASCADE
);

CREATE INDEX idx_mqtt_login_rules_org ON mqtt_login_rules(org_id);

COMMENT ON TABLE mqtt_logins IS 'Broker logins for an org''s devices. Read by the broker''s login sync through mqtt_broker_logins().';
COMMENT ON TABLE mqtt_login_rules IS 'Topics a broker login may use beyond the org-wide rule an org login gets.';

-- RLS: org isolation, USING-only. Not FORCE: the export function reads across
-- orgs as the tables' owner.
ALTER TABLE mqtt_logins ENABLE ROW LEVEL SECURITY;
CREATE POLICY org_isolation_mqtt_logins ON mqtt_logins
    USING (org_id = current_setting('app.current_org_id')::BIGINT);

ALTER TABLE mqtt_login_rules ENABLE ROW LEVEL SECURITY;
CREATE POLICY org_isolation_mqtt_login_rules ON mqtt_login_rules
    USING (org_id = current_setting('app.current_org_id')::BIGINT);

-- The broker's login sync reads every org's logins through this, with no org
-- set, so it runs as the tables' owner. It returns:
--   * for an `org` login, `readwrite <slug>/#`;
--   * for any login, its stored rules under its own slug or naming one device on
--     the older `trakrf.id/<id>/` base.
-- Only for live logins of live orgs, whose username is the org's slug or
-- `<slug>.<name>`. A slug with a dot is skipped: the sync takes a login's slug
-- to be the part before its first dot.
CREATE FUNCTION trakrf.mqtt_broker_logins()
RETURNS TABLE (username text, password_hash text, access text, topic text)
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = trakrf, public
AS $$
    WITH live AS (
        SELECT l.id, l.username, l.password_hash, l.scope, o.identifier::text AS slug
        FROM trakrf.mqtt_logins l
        JOIN trakrf.organizations o ON o.id = l.org_id
        WHERE l.deleted_at IS NULL
          AND o.deleted_at IS NULL
          AND pg_catalog.strpos(o.identifier, '.') = 0
          AND (l.username = o.identifier
               OR pg_catalog.starts_with(l.username, o.identifier || '.'))
    )
    SELECT live.username, live.password_hash, 'readwrite', live.slug || '/#'
    FROM live
    WHERE live.scope = 'org'
    UNION
    SELECT live.username, live.password_hash, r.access, r.topic
    FROM live
    JOIN trakrf.mqtt_login_rules r ON r.login_id = live.id
    WHERE pg_catalog.starts_with(r.topic, live.slug || '/')
       OR r.topic ~ '^trakrf\.id/[^+#/]+/';
$$;

COMMENT ON FUNCTION trakrf.mqtt_broker_logins() IS
    'Every live broker login and its topic rules, for the broker''s login sync only.';

-- Final grants, set here because default privileges act as soon as the objects
-- exist: only the broker may run the function, and a role that can read
-- mqtt_logins without writing it reads every column except password_hash.
DO $grants$
DECLARE
    r record;
BEGIN
    REVOKE ALL ON FUNCTION trakrf.mqtt_broker_logins() FROM PUBLIC;
    FOR r IN
        SELECT a.grantee::regrole::text AS role
        FROM pg_catalog.pg_proc p, pg_catalog.aclexplode(p.proacl) a
        WHERE p.oid = 'trakrf.mqtt_broker_logins()'::regprocedure
          AND a.grantee <> 0
          AND a.grantee <> p.proowner
    LOOP
        EXECUTE format('REVOKE ALL ON FUNCTION trakrf.mqtt_broker_logins() FROM %s', r.role);
    END LOOP;

    FOR r IN
        SELECT a.grantee::regrole::text AS role
        FROM pg_catalog.pg_class c, pg_catalog.aclexplode(c.relacl) a
        WHERE c.oid = 'trakrf.mqtt_logins'::regclass
          AND a.grantee <> 0
          AND a.grantee <> c.relowner
        GROUP BY a.grantee
        HAVING bool_or(a.privilege_type = 'SELECT') AND NOT bool_or(a.privilege_type = 'INSERT')
    LOOP
        EXECUTE format('REVOKE SELECT ON trakrf.mqtt_logins FROM %s', r.role);
        EXECUTE format('GRANT SELECT (id, org_id, username, scope, created_at, deleted_at) ON trakrf.mqtt_logins TO %s', r.role);
    END LOOP;

    -- Local and CI databases have no broker role.
    IF EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = 'trakrf-broker') THEN
        GRANT EXECUTE ON FUNCTION trakrf.mqtt_broker_logins() TO "trakrf-broker";
    END IF;
END
$grants$;
