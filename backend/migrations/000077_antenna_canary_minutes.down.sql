SET search_path = trakrf, public;
SET LOCAL lock_timeout = '5s';

DROP INDEX IF EXISTS idx_tags_normalized_value_location;
DROP TABLE IF EXISTS antenna_canary_minutes;
