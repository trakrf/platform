-- If logins exist, delete them and wait for a broker sync to show them gone
-- before rolling back: with the function missing, the sync keeps its last files.
DROP FUNCTION IF EXISTS trakrf.mqtt_broker_logins();
DROP TABLE IF EXISTS trakrf.mqtt_login_rules;
DROP TABLE IF EXISTS trakrf.mqtt_logins;
