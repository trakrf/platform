-- Restores normalize_tag_value as 000039 wrote it and recomputes stored values.
SET search_path = trakrf, public;
SET LOCAL lock_timeout = '5s';
LOCK TABLE trakrf.tags IN ACCESS EXCLUSIVE MODE;

CREATE OR REPLACE FUNCTION trakrf.normalize_tag_value(v text) RETURNS text
    LANGUAGE sql IMMUTABLE PARALLEL SAFE
    AS $$
        SELECT pg_catalog.regexp_replace(
                   pg_catalog.regexp_replace(pg_catalog.upper(v), '[^0-9A-F]', '', 'g'),
                   '^0+(?=[0-9])', '')
    $$;

COMMENT ON FUNCTION trakrf.normalize_tag_value(text) IS 'TRA-944: hex tag-value match key (uppercase, strip non-hex, strip leading zeros keeping >=1 digit); mirrors handheld getMatchingKey. Shared by tags.normalized_value and the ingest query. TRA-1076: pg_catalog-qualified built-ins rather than a pinned search_path, to stay inlinable.';

ALTER TABLE trakrf.tags
    ALTER COLUMN normalized_value SET EXPRESSION AS (trakrf.normalize_tag_value(value));
