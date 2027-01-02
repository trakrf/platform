-- normalize_tag_value stopped one zero early when the first significant digit
-- is a letter: 0000ABC1 became 0ABC1, which never matched a tag registered as
-- ABC1, so fixed-reader ingest and kit scans dropped the read as unknown. It
-- now strips every leading zero and still keeps one digit of an all-zero value.
SET search_path = trakrf, public;

-- Ingest reads tags for every tag read. SET EXPRESSION rewrites the table under
-- an exclusive lock, so fail after 5 s instead of queueing reads behind it.
SET LOCAL lock_timeout = '5s';
LOCK TABLE trakrf.tags IN ACCESS EXCLUSIVE MODE;

-- Still pg_catalog-qualified and not pinned, so the planner can inline it
-- (000039). The inner replace leaves only 0-9A-F, so any next character is a digit.
CREATE OR REPLACE FUNCTION trakrf.normalize_tag_value(v text) RETURNS text
    LANGUAGE sql IMMUTABLE PARALLEL SAFE
    AS $$
        SELECT pg_catalog.regexp_replace(
                   pg_catalog.regexp_replace(pg_catalog.upper(v), '[^0-9A-F]', '', 'g'),
                   '^0+(?=.)', '')
    $$;

COMMENT ON FUNCTION trakrf.normalize_tag_value(text) IS 'Hex tag-value match key: uppercase, strip non-hex, strip every leading zero (an all-zero value keeps one). Mirrors the frontend getMatchingKey. Shared by tags.normalized_value and the ingest and kit queries. Built-ins are pg_catalog-qualified rather than pinned by search_path, to stay inlinable.';

-- Replacing the function does not touch stored values. This recomputes them for
-- every row and rebuilds idx_tags_normalized_value, without firing row triggers.
ALTER TABLE trakrf.tags
    ALTER COLUMN normalized_value SET EXPRESSION AS (trakrf.normalize_tag_value(value));
