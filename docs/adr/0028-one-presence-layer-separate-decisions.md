# ADR 0028 — One presence layer, separate decisions

Date: 2026-11-28
Status: Proposed
Tracking: TRA-1369, TRA-1415, TRA-1420, TRA-1414, TRA-1402, TRA-1118

## Context

Four parts of the backend read the same RF reads, and each has its own idea of
"heard" and "gone":

- zone arbitration (ADR 0027): a 10 s window, a 6 dB margin, a 5 s dwell and
  10 min of silence, tuned only by environment variables;
- crossing: a 5 s window, a 30 s gap and at least 2 reads;
- geofence: an RSSI threshold and an age-out, tuned per output → org → system
  (`geofence.Resolve`);
- the location map, which needs a live position and would
  otherwise grow a fourth age-out.

Kept apart, they disagree in front of a customer. The map can show someone in
the Dock while the Dock alarm has just aged out, or an alarm can fire on a room
the map shows as empty.

Stored location is too slow for the map. ADR 0005 and the minute-granularity
work store one row per asset per minute, and ADR 0027 makes that row
deliberately strict: a walker is stored within about 4 s of arriving (worst
8.8 s), but a still badge at a room boundary still moves about six times an
hour, and stays-not-passes will make stored history wait for a stay (30–60 s).
A map that polls stored location trails a walker by that much. The
minute-granularity work rejected a configurable bucket size "until someone
asks"; people tracking is that ask, and this ADR answers it without changing
the bucket.

## Decision

1. **One presence layer, shared.** Per asset and scan point it keeps calibrated
   levels: raw RSSI plus a per-scan-point offset, a floor below which a read
   does not count, a minimum read count and a window
   (`backend/internal/presence/signal.go`, `Signal`). From those it derives two
   things: **heard at a location** (level and last heard), and the **live room**
   (the strongest location, with its lead over the runner-up as a confidence).
   Nothing in it names a technology.

2. **Separate decisions on top of it.** Each output is its own decision over
   the layer, with its own rules:
   - **Live map:** the live room, its confidence and its age-out.
   - **Stored history:** margin, dwell and the return rule (ADR 0027); later,
     stays rather than passes. It stays minute-granular.
   - **Crossing:** fade and grow at a gate.
   - **Alarms:** raw per-location presence, **never the arbitrated room**. A
     person who passes a door in 2 s must trip an egress alarm, and a dwell
     would swallow it. Fail toward off (ADR 0026), the 30 s on-time, the 10 s
     refresh and the startup grace are unchanged.

3. **One tuning model, in tiers.** Precedence, highest first: scan point →
   location (the age-out of a presence-mode output there) → org → technology
   default → system (`backend/internal/presence/tuning.go`, `Resolve`). The
   scan-point tier is `scan_points.metadata.presence`, the org tier
   `organizations.metadata.presence_defaults`; arbitration's environment
   config is the system tier. Every setting the layer uses lives in a tier, not
   in code, so a set fitted from a day of reads later is just another tier.
   - A per-scan-point **offset** corrects hardware bias (antenna gain, cable
     loss, reader power, a different gateway model). The margin is noise
     tolerance and is not per location. Every capture so far is from
     identical GL-S10s, so no offset has a measured value yet.
   - **One answer to "when did they leave".** At a location with a
     presence-mode output, the live age-out *is* that output's resolved
     `age_out`, so the map and the alarm agree. Elsewhere it is the
     technology default.

4. **Reads go in, events come out; durable outputs are decided in the scan
   transaction, side effects run after commit.**

   ```
   reads ─► presence layer ─┬─► stored move (asset_scans, location_changes) ─┬─► webhooks (asset.moved)
                            │                                                  └─► notifications
                            ├─► alarm fire (alarm row + trigger) ──────────────┬─► GPO drives
                            │                                                  └─► notifications (geofence exit)
                            └─► live record (map) — after commit, not durable
   ```

   - Inside the transaction: the stored move, the alarm row and its
     notification trigger, the webhook outbox row. They commit or roll back
     with the reads that caused them, so no in-memory state runs ahead of the
     database. This is the pattern arbitration (`Evaluate` / `Apply`),
     crossing and geofence's `Stage` already follow.
   - After commit: live records, GPO drives, webhook delivery. A rolled-back
     scan never reaches a consumer.
   - Webhooks come from **stored** moves only. An integration gets the strict
     history, not boundary wobble. Geofence-exit notifications keep coming
     from alarm fires, at raw-presence timing, not from stored history.
   - `alarm_events` and `output_drives` stay the alarm output's history.

5. **Small explicit state machines, composed, with pure transitions.**

   | Machine, keyed by | States | Transitions emit |
   |---|---|---|
   | asset × location (heard) | unheard → heard → aged out | presence ON/OFF (once geofence moves on), not-heard |
   | asset (live room) | unplaced → in room L (confidence) | live records |
   | asset (stored room) | at L → pending L′ → at L′ | stored move → webhooks, notifications |
   | output device | idle → on → refreshing → off | GPO drives, alarm rows |

   The stored-room machine consumes the layer's levels; alarms consume the
   heard machine, never a room machine; each output keeps its own guarantees.
   A transition is (state, read or tick, clock) → (state, events), with an
   injectable clock, so the replay harness (`TestSweep` and the homelab
   captures) drives it exactly as production does. A new rule is a new
   transition.

6. **One actor per org.** Each org's live and heard machines are owned by one
   goroutine with a bounded mailbox (`backend/internal/actor/actor.go`).
   Clock ticks (age-out) go into the same mailbox, so nothing else touches the
   state and there are no cross-org locks. Order only matters within an asset,
   and an asset belongs to one org. Overflow drops the oldest reads and counts
   them (`presence_mailbox_dropped_total`): reads are QoS 0, and buffering
   them produces phantom presence. Ticks and snapshot requests are never
   dropped. On stop the mailbox is dropped; on start the snapshot falls back to
   stored locations. The org is also the sharding key if the engine ever runs
   on more than one replica.

   **Ingest runs on the org's actor too (TRA-1420).** The paho handler runs on
   one goroutine for every org, in arrival order (`OrderMatters` is never set
   false: with it false, paho runs each message in a goroutine of its own,
   `paho.mqtt.golang` `router.go`, `matchAndDispatch`, which loses per-org
   order). So it only routes: topic → org from the in-memory registry, then an
   enqueue on that org's ingest actor that never blocks and never takes a
   database connection. The actor does the audit insert, the parse, the scan
   transaction, post-commit evaluation and the hand-off to the live tier, with
   its own crossing tracker and arbiter, so one slow org no longer delays
   another. A topic the registry misses goes to one fallback actor, which
   audits it and resolves it in the database before handing it to its org, so
   a later message for that org that hits the registry can overtake it; misses
   only happen in the Subscribe/registry race, so that is accepted.
   Both mailboxes drop the oldest message on overflow, and drop a message
   that waited longer than 10 s (one presence refresh period) when it is
   dequeued. Both drops are counted by org and reason in
   `ingest_mailbox_dropped_total`, the wait in `ingest_mailbox_lag_seconds`,
   and both mailboxes are dropped on stop. The capacity alone bounds how many
   messages wait, not how long: a read handled late is judged at its arrival
   time against wall-clock age-outs (the egress latch sweep, the live map's
   expiry), which fires a second alarm or flips a tag to not heard. A dropped
   message was never audited, so it leaves no `tag_scans` row. It needs a CS463
   bench check (alarm ON latency, age-out OFF, refresh) before it reaches an
   org with live alarms.

7. **Each scan point has a role, and the engine owns every role.** One
   component owns each move (ADR 0027), engine-wide:
   - **Zone:** the read point covers a room and the stored-room machine
     arbitrates it. BLE gateways default to this.
   - **Portal:** read points straddle a door; crossing owns the move (From/To)
     and arbitration never moves an asset on its reads. CS463 multi-antenna
     gates default to this.
   - **Presence only:** reads feed alarms and "heard at this location" but
     never move an asset.

   Roles are tiered like the rest of the tuning. Where a site has both, a
   portal move reseeds the stored-room machine, the way a seed does after a
   restart, so a weak zone read on the far side cannot move the asset straight
   back; a replay fixture covers that hand-over. Until crossing moves onto the
   layer, the role is implied by device type
   (`ARBITRATION_DEVICE_TYPES`).

8. **The live feed carries position records, not room changes.** One record
   per asset, in both the snapshot and the change feed
   (`backend/internal/presence/record.go`):
   - `asset_id`, `observed_at`, `source` (`rssi_arbiter`, `fixed_reader`,
     `stored` for a snapshot fallback, later `aoa`);
   - `location_id`, the live room; `confidence`, 0–1, the lead over the
     runner-up room divided by 6 dB; `alternate_location_id`, the runner-up,
     set only when the lead is under 3 dB, so the map shades both rooms. The
     thresholds live in the producer, not the map;
   - `stored_location_id`, the strict-tier room;
   - reserved and unset until Bluetooth AoA: `map_location_id`, `x_m`, `y_m`,
     `accuracy_m`. Coordinates are site meters in the positioning engine's
     frame, never image percentages; a per-map calibration turns them into
     pixels;
   - a `not_heard` record when the asset has aged out of every location.

   "Changed" is the producer's call: for RSSI a live-room, alternate or stored
   change; for fixed readers, a pass-through read's room or a stored move; for
   AoA later, movement beyond `accuracy_m`. The feed only delivers and
   throttles, to about once a second per asset, keeping the latest record.
   `observed_at` is the server receive time for BLE (gateway clocks are not
   comparable) and the reader time capped at receive time for UHF.

## Consequences

- **Responsiveness comes from the live tier; stored history stays strict and
  minute-granular.** A configurable bucket size and change-based storage are
  not taken: parked-asset storage cost is
  unchanged, and the minute bucket keeps its free debounce of movement events.
  History cannot replay a fast walk at second resolution; that is accepted.
- Fixed readers go through the same layer. Without arbitration each read
  passes through: the live room is the read's location, with confidence from
  its lead over the other locations heard in the window. A CS463 portal's live
  room can therefore alternate between its two sides while a tag is in the
  door, throttled to once a second; crossing still owns the stored move.
- Live state is in memory and on one replica, like the arbiter and geofence.
  After a restart the snapshot reports each asset's stored room as
  `source: stored`, so a map's first frame is never empty, and the live room
  returns within about one window of the asset being heard.
- The arbiter's per-asset levels and the live room are computed from one
  `Signal` in one `Evaluate`, so they cannot disagree. Geofence and crossing
  still keep their own windows until they move onto the layer; there
  the alarm guarantees above must hold, verified on a CS463 bench.
- The live age-out reads output and org tuning through a short cache (30 s),
  so a tuning change reaches the map within that long. A failed lookup keeps
  the last good value and is logged; it never fails a scan.
- Aspiration, not decided here: fitting offsets, margin, dwell and stay to a
  site's detection goals from a day of reads, with `TestSweep` as the
  evaluation loop and walks, turntable runs and manual saves as the labels.
