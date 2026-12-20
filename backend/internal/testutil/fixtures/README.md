# Test fixtures

Real device payloads for the ingest tests.

- `cs463_heartbeat.json`: the wire payload a CS463 reader publishes on its reads topic every 30 s.
  Captured with `mosquitto_sub` on 2026-12-12. It is compact, as sent.
  The reader name and the two serial numbers are placeholders. This file must stay byte-exact:
  do not run a formatter on it, and do not add a trailing newline.
- `cs463_read.json`: a real broker capture of a CS463 read. It replaced a synthetic
  scan fixture (git log: "replace synthetic scan fixtures with real broker captures").
  It is stored pretty-printed, so it does not show the wire spacing.
