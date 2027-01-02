# mqtt-rpc — MQTT-RPC reader control daemon (`mqtt-rpcd`)

A small, self-contained Go daemon that puts a fixed RFID reader behind a neutral
**MQTT JSON-RPC control contract**. It runs *on* the reader (or alongside it),
subscribes to an RPC topic, translates calls to the reader's native config API,
and replies over MQTT. The cloud never speaks the reader's native protocol — only
this contract.

First (and currently only) adapter: **CSL CS463** (Indy RS2000), which has no
inbound control channel reachable from the cloud — so control is brokered:
`cloud → MQTT RPC → mqtt-rpcd (on the reader) → localhost HTTP/servlet`.

Build: `go build ./cmd/mqtt-rpcd`. Deploy: see `/deploy/edge/mqtt-rpc/`.

---

## The contract (the durable artifact)

The contract is **the wire format below**, not a shared library. Each side (this
daemon, the TrakRF cloud backend, a future Rust adapter) implements these JSON
shapes independently. Conformance is guaranteed by the integration test, not by a
shared Go package — so a port to another language changes nothing here.

### Topics (built on the reader's reads topic `trakrf.id/{client_id}/reads`)
| topic | direction | purpose |
|---|---|---|
| `trakrf.id/{client_id}/rpc` | cloud → daemon | RPC requests (daemon subscribes) |
| *(the request's `src`)* | daemon → cloud | response, routed to the caller's `src` topic |
| `trakrf.id/{client_id}/status` | daemon → cloud | retained status document (presence, version, reader-API health) + MQTT LWT; see "Reader-API health and wedge recovery" |

The daemon connects with a **distinct** MQTT client id (`{client_id}-rpc`) so it
never evicts the reader's own reads connection.

### Frame (Shelly Gen4-style JSON-RPC)
```jsonc
// request → …/rpc
{"id": 42, "src": "trakrf-cloud/<inst>/reply/42", "method": "Reader.SetConfig",
 "params": {"tx_power_dbm": [{"antenna": 1, "power": 30.0}]}}

// success → topic named in src
{"id": 42, "dst": "trakrf-cloud/<inst>/reply/42",
 "result": {"applied": "pending_reload", "effective_at": "next_inventory_cycle"}}

// error → topic named in src   (JSON-RPC codes: -32601 method, -32602 params, -32603 internal)
{"id": 42, "dst": "trakrf-cloud/<inst>/reply/42",
 "error": {"code": -32603, "message": "…"}}
```

### Methods
**Portable core** (identical value-semantics across readers):
- `Reader.GetCapabilities` → `{contract_version, reader_model, antennas, tx_power:{min_dbm,max_dbm,per_antenna}, supports[], unsupported[], daemon:{version, update?:{state,target,error,at}, credential_pubkey?}}` — static, never touches the vendor `/API`. `credential_pubkey` is the key a new broker password is sealed to, for `Daemon.RotateCredential` (refusals `-33004`); see [CREDENTIALS.md](CREDENTIALS.md)
- `Reader.GetConfig` → `{tx_power_dbm:[{antenna,power}], …}`
- `Reader.SetConfig(params=ReaderConfig, partial)` → `{applied: "immediate"|"pending_reload", effective_at?}`
- `Reader.GetStatus` → `{online, reading, active_profile?, antenna_faults?, power_reduced?}` — `reading` is false when no enabled antenna is being driven. See "Antenna faults"

**Capability-flagged management** (declared per adapter in `supports[]` / `unsupported[]`):
- `Gpo.Set(params={port, on, pulse_ms?})` → `{port, on, pulsed}` — supported by the CS463 adapter. See "Alarm outputs".
- `Scan.Start`, `Scan.Stop` — reserved; `unsupported` on the CS463.

**Daemon** (acts on mqtt-rpcd itself; never touches the vendor `/API`):
- `Daemon.Update(params={version, url, sha256, signature})` → `{accepted, from, to}` once verified; the install follows the reply. Refusals are error `-33002`. See "Remote update".
- `Reader.Reboot`, `Reader.Shutdown(params={requested_by?})` → `{action: "reboot"|"shutdown", in_ms}`; the clean reboot or power-off follows the reply. Listed in `supports[]` when the daemon runs on a host it can reboot. Refusals are error `-33003`. See "Reboot and shutdown".

Rules: neutral config (no vendor terms like "operation profile" leak into the
wire); a new tunable is a field, not a method; `applied` is explicit; the contract
is versioned via `contract_version`.

### CS463 adapter specifics
- TX-power range is **10.0–31.5 dBm, step 0.5** (Indy RS2000 operational range;
  the firmware's raw field accepts 0–32 but that is not the calibrated envelope).
- `SetConfig` is `applied: pending_reload`: it writes the reader's active
  operation profile via the web **servlet** (`OperationProfileDetail`, cookie
  auth — the `/API` `setOperProfile` can't set antenna enablement on web-app
  1.3.23). It stops the inventory event first, because a write beside a faulted
  antenna does not stick, verifies that enablement and power took, then starts
  the event again, also when the write failed (a brief read pause). If someone
  takes the reader's only login slot in between, the daemon logs every reader
  session out to start reads again, and logs a warning. The form
  fills power and dwell **by position over the ports the reader has**: a CS203X
  has ports 3 and 4 and takes two values. Given four, it puts port 2's power on
  port 4.
  It also clears every tag filter and checkbox it is not sent, so the daemon reads
  those from the vendor's own file and sends them back.

### Antenna faults
The reader shuts an antenna off when too much of its power comes back (MAC error
`0x0309`, the reflected-power guard, 24 dBm). The cause is physical: nothing on
the port, a loose connector, a bad cable or antenna. The daemon checks every
30 s and in `Reader.GetStatus`, and:

1. **Keeps the other antennas reading.** Left alone, one faulted antenna stops
   the whole antenna cycle, so every antenna goes silent. The profile's
   `reconfigAntennaPortError` prevents that. Every profile write turns it on.
   On a profile made before the daemon did, the first check after a reconcile
   does. If it cannot, `antenna_check_error` says so and it tries again every
   5 minutes.
2. **Reports it**: `antenna_faults` on the retained status and in `GetStatus`.
3. **Tries it again** at the same power on the first check, for a brief fault.
4. **Lowers its power** if it is still faulted on the next check, or faults again
   within 10 minutes: 3 dB a check,
   to a floor of **20 dBm**, where a port with nothing on it no longer trips.
   `power_reduced` then shows what was asked for and what is applied, also after
   a restart (`/opt/trakrf/recovery/power-reduced.json`). An antenna that still
   faults at 20 dBm is left off and tried again every 10 minutes, because each
   try pauses the others. So is one that faults for another reason than `0309`.

**The daemon never raises the power again**; only a person knows the cable was
fixed. `Reader.SetOperProfile` with another power on that antenna does, and clears
the entry.
**`reading: true` with an antenna reduced to 21 dBm or less does not mean it
works**: a missing one also runs clean there. `READERD_AUTO_RECOVERY=false`
reports faults, and neither tries an antenna again nor lowers it. The setting in
step 1 is part of the golden config, so only `READERD_RECONCILE=false` stops it.
With it, a faulted antenna is still tried again, but its power is never lowered.
While another operation profile than ours is active, faults are only reported.
Whenever the daemon cannot recover an antenna, `antenna_check_error` says why.

An error the reader ties to no antenna is reported as antenna 0. It stays listed
until the vendor app restarts, and the daemon does nothing about it.

Do not turn on the vendor's own retry (`retryErrorAntennaPortTime`). On web
application 1.3.23 it can leave an antenna off while the reader shows it as
running. The daemon keeps it at 0.

### Alarm outputs (`Gpo.Set`)
Alarm outputs fail toward off: a horn stuck on is worse than one cut short
(`docs/adr/0026-an-alarm-output-fails-toward-off.md`).
- **No ON latches.** Every ON releases itself: after `pulse_ms`, or after the
  default on-time when it names none (30 s, `READERD_GPO_DEFAULT_ON`), and never
  later than the **60 s hard cap**, whatever is asked for (a longer request is
  cut, with a warning). The cloud holds a wanted output on by re-sending ON.
- **A failed command never cancels a release.** If a repeat ON fails, the output
  still goes off when the last good ON runs out. A failed first ON also gets a
  release, because a call that timed out may still have moved the pin. A release
  whose OFF fails is logged and retried every 5 s until it lands. After a failed
  ON, the OFF also repeats every 5 s until `/API` accepts one: a vendor app that
  was hung can apply the ON late, after sysfs has turned the output off.
- **Safe state at start and stop.** The daemon drives all four ports off when it
  starts (a crash, a `kill -9` or the previous version may have left one on) and
  again when it stops (a release timer dies with the process, and a halted
  board on PoE holds its last GPO state). After the stop sweep it refuses ON.
  Each port's result is logged. The start sweep repeats every 5 s on each port
  until `/API` accepts the OFF, because a hung vendor app may still hold an ON
  from before the restart.
- **Every OFF also goes below the vendor app.** It writes the kernel GPIO line
  (`/sys/class/gpio`, needs root), then `/API`, then the line again, so it
  lands while `/API` is wedged. ON uses `/API` only. Pin map and timings:
  `docs/cs463-reader-references.md`.

---

## Validating the contract (integration test)

The contract is proven end-to-end against real hardware, not via shared types:

1. Deploy `mqtt-rpcd` to a CS463 (`/deploy/edge/mqtt-rpc/install.sh`), pointed at
   a broker.
2. Publish `Reader.GetCapabilities` / `GetConfig` / `SetConfig` to
   `trakrf.id/{client_id}/rpc` with a `src` reply topic; assert the responses.
3. For `SetConfig`, verify the change landed on the reader independently of the
   RPC reply by reading `/opt/EmbeddedGlassFish/config/OperationProfileCS463`
   (`antennaTransmitPower` = dBm×10, `enableAntenna` = bool[16]) over SSH —
   contention-free (no `/API` login needed).
4. Restore the baseline.

This was run live on `cs463-212` through the preview broker
(`mqtt.preview.gke.trakrf.id`) with the TrakRF cloud backend as the RPC client
(see PR #495). The Go unit tests in this module cover the adapter, servlet
encoding, single-session auth sequencing, and the wipe guard against fakes; the
live test covers the wire + the firmware behavior the fakes can't.

---

## Golden-config reconcile (TRA-1002)

Once the reader's `/API` answers, the daemon **converges the reader to the golden `TrakRF mqtt-rpc`-named
entities** — the exact ingest wiring validated in TRA-994 — so every reader provably
has what ingest needs, idempotently and safe to re-run. The golden definitions are
owned as code (`internal/readerd/cs463/golden.go`); reconcile is list-then-add-or-mod.
The health monitor decides when it runs: when `/API` first answers after the daemon
starts, again after every outage, and every 5 min while one keeps failing. See
"Reader-API health and wedge recovery".

### Owned entities (all `TrakRF mqtt-rpc`-prefixed — the name *is* the ownership claim)
| Entity | Name | Reconciled |
|---|---|---|
| MQTT Server (CloudServer) | `TrakRF mqtt-rpc MQTT Server` | **No — hand-crafted out-of-band** (needs broker creds + TLS cert), referenced by name |
| Operation Profile | `TrakRF mqtt-rpc Profile` | **Create-if-absent** — daemon creates it (`setOperProfile` + servlet) with an **antenna-1-only @ 30 dBm** default (dwell 500 on every slot); **antennas, power and dwell are left untouched if it already exists** so operator `SetConfig` tuning survives. Two exceptions: "Antenna faults" |
| Data Format | `TrakRF mqtt-rpc Data Format` | Yes — trimmed JSON, numeric RSSI (`RSSI_Number`, parser PR #502) |
| Trigger | `TrakRF mqtt-rpc Trigger` | Yes — reader-side RSSI gate (`≥ -80 dBm` knob), all antennas |
| Resultant Action | `TrakRF mqtt-rpc Action` | Yes — MQTT → server + format |
| Event | `TrakRF mqtt-rpc Event` | Yes — dedup=500ms, antennaDifferentiation=on, enable=on |
| Data Format (heartbeat) | `TrakRF mqtt-rpc Heartbeat Format` | Yes — seven reader/heartbeat fields, no tag list |
| Heartbeat | `TrakRF mqtt-rpc Heartbeat` | Yes — MQTT through the golden server, in its own format, enabled, every 30 s |

The heartbeat pair is its own step, run after the reconcile (read chain and event
re-arm) has succeeded, in its own session and on its own deadline. A reader
commissioned with the `heartbeat` step is adopted without a write.
The interval is held at 30 s (the vendor app's minimum): any other value is set back.
A reader that refuses the heartbeat **does not block reads or the golden-config
status**: the daemon logs an error (`heartbeat not set on the reader`) and carries on,
and tries again only at the next reconcile (daemon start, or after an outage). The
usual cause is the daemon's web user lacking the heartbeat right, which answers
`No authorization access right!`; the commissioning `setup` step grants it as
`HeartBeatNotification=3`. A heartbeat step that runs out of time, or finds the
session slot busy, is not a refusal: the daemon retries that step alone every 5
minutes. The reconcile is not run again for it, so inventory is not interrupted.

**Ownership boundary: the daemon mutates ONLY `TrakRF mqtt-rpc *` entities** — never
stock/`Default`/`Example` entities. For a conflict it cannot own (e.g. another enabled
MQTT-publishing event that would double-publish), it *warns the operator*, it does not
disable or modify the foreign entity.

Reads/verify use `/API list*`; writes use `/API add*`/`mod*`. The write transport is
pluggable per entity (the `entitySpec` seam) so any entity can flip to the servlet
path if a firmware proves an `/API` write unreliable — **no firmware floor is
required**. Reconcile **always re-arms** (disable→enable) the golden event on startup,
defensively: the CS463 doesn't *reliably* auto-start inventory — an event with
`enable=true` sometimes publishes nothing until a disable→enable cycle kicks the engine
(operator-confirmed; a bare `enable(true)` is a no-op). A clean boot often auto-starts,
but the daemon can't tell, so it always arms to guarantee reads (cost: one inventory
cycle if reads were already flowing). (A future on-demand `Reader.Reconcile` RPC against
an already-reading reader should gate the re-arm on whether config changed.)

### Commissioning prerequisites (done in the same SSH session that installs the daemon)
1. Hand-craft the `TrakRF mqtt-rpc MQTT Server` CloudServer entry — `setServerID` (broker
   host/port/TLS/creds + the platform `scan_device.publish_topic`) plus `setServerCertificate`
   to upload the broker CA cert. The daemon reads it for its own broker connection and the
   golden chain references it by name.
2. **No profile to create** — the daemon creates `TrakRF mqtt-rpc Profile` itself on first
   reconcile (antenna-1-only @ 30 dBm default, dwell 500 on every slot), then leaves it
   alone. Tune antennas/TX-power per-reader afterward via `Reader.SetConfig`. The stock
   `Default Profile` is never touched.
3. Existing readers provisioned under the old `TrakRF MQTT` name must set
   `READERD_CLOUDSERVER_ID` until migrated (the default is now the golden name).

Enabling the golden event makes `TrakRF mqtt-rpc Profile` the active profile (the reader's
activation mechanism); on reboot the reader activates the enabled event's profile, but
inventory still needs the startup re-arm (above) to begin publishing.

### Config
- `READERD_RECONCILE` — `true` (default) runs reconcile whenever `/API` is healthy and the config is not yet applied; `false` pins config. Set `READERD_EVENT_ID` with it: a power cut during a profile write leaves the event stopped, nothing then starts it again, and without the ID the daemon does not start either.
- `READERD_CLOUDSERVER_ID` — defaults to `TrakRF mqtt-rpc MQTT Server`.

### Bench verification (cs463-212, 2026-06-17) — VALIDATED on live hardware
Unit tests cover parsing, drift, the reconcile decision table, re-arm gating, and the
dwell fix against fakes. The full path was then run against the **live reader** (the
guarded `TestLiveReconcile`, `CS463_LIVE=1`), additive and self-restoring:
- [x] **Read parsing** — all five `list*` + `getOperProfile` parse correctly; real
      captures pinned as CI fixtures (`testdata/cs463-212_*.xml`, `realcapture_test.go`).
- [x] **Read-side diffs match reality** — `eventDrift`/`actionDrift`/`dataFormatDrift`/
      `triggerDrift` read the exact live attr names/casing; `action_mode` comes back as
      the human form `"Low Latency Alert to Server"`; golden Data Format is field-identical
      to the live `TrakRF-data-format`.
- [x] **`/API` write contract** — all four entity `add`/`mod`/`list`/`del` succeed on
      hardware with our exact golden params (`setOperProfile`'s footgun does not extend
      to event-engine entities).
- [x] **Full reconcile lifecycle** (real `reconcileGolden`/`Adapter.Reconcile` driving
      the reader): create → `changed=true` + all four present, no drift; second run →
      `changed=false` (idempotent no-op); injected dedup drift → `changed=true` + event
      reconciled back to 500; `verifyServerAndProfile` passes with prereqs / fails loudly
      without.
- [x] **End-to-end commission + reboot** — cs463-212 was stripped to stock (all
      non-`Example*` entities removed), the golden MQTT Server hand-crafted (`setServerID`
      + `setServerCertificate` → real preview broker), and the daemon's real
      `Adapter.Reconcile` stood up the golden chain on the stock `Default Profile`. After a
      **reboot** the reader came back **self-sufficient off the golden set alone**: active
      profile `Default Profile`, all five golden entities present, golden event enabled,
      both firmware + daemon MQTT clients reconnected to preview — zero dependency on any
      deleted old entity.

To re-run on a reader: `CS463_LIVE=1 CS463_IP=… CS463_WEB_PASS=… go test ./internal/readerd/cs463/ -run TestLiveReconcile`.

Open (non-blocking): **partial-failure policy** — reconcile aborts on first entity
error (logged, non-fatal to RPC); revisit if a real reader ever needs
best-effort-continue.

---

## Boot entropy: the hardware RNG

The CS463 kernel (i.MX6, 4.14) seeds its RNG only from interrupts: it registers
the SoC's CAAM generator as `/dev/hwrng` but never credits it (`rng_core`
quality 0), and the image has no `rngd` or `haveged`. So `random: crng init done`
landed **96–388 s** after a boot. Until then `getrandom(2)` blocks, and both TLS
clients wait: this daemon's broker link (`crypto/rand: blocked for 60 seconds`)
and the vendor app's CloudServer MQTT client, which carries the reads.

The first thing `mqtt-rpcd` does at start is read 512 bytes from `/dev/hwrng`
and credit them to the kernel with `RNDADDENTROPY` (`internal/hwrng`). The log
line is `credited the hardware RNG to the kernel` (`source: rng-caam`,
`bits_offered`, and `entropy_avail` before and after).
- It credits only `rng-caam`, the generator measured on the CS463. For any other
  `rng_current` (`none`, unreadable, …) it skips and leaves the kernel alone.
- It refuses output in which any 16-byte window appears twice: constant output,
  a cycle starting anywhere, or a tail that sticks partway.
- It gives up after 2 s and never credits a later answer.

A failure is only a warning: the reader falls back to the old slow boot.

Why it is built this way:
- **In the daemon, not in a separate unit.** `Daemon.Update` replaces only this
  binary, so a fix anywhere else would never reach a reader that has no SSH.
  The daemon starts at about 15 s of uptime, well before the vendor app's first
  TLS handshake.
- **From the hardware, not from a saved seed.** It needs no saved state, so it
  works on the first boot after a reflash (which wipes `/opt`) and after a power
  pull. Crediting a saved seed is unsafe on exactly those boots: one that is
  never rewritten gets credited twice.
- **Not `rng_core.default_quality=` on the kernel command line.** That edits
  the bootloader environment, which no update over the broker can do.

Measured on cs463-212 (2026-11-09), over 5 clean reboots (seconds of uptime):

| Boot | daemon start | `crng init done` | daemon on broker |
|---|---|---|---|
| 1 | 15.4 | 16.0 | 18.1 |
| 2 | 15.9 | 16.5 | 18.5 |
| 3 | 15.7 | 16.3 | 18.2 |
| 4 | 24.2 | 24.6 | 26.7 |
| 5 | 15.9 | 16.5 | 18.5 |

Before the change, the same reader's `crng init done` was at 106.8 s and the
daemon waited 96 s on `crypto/rand`. After it, the vendor CloudServer was on the
broker within seconds of `/API` serving (boot 4: 110.8 s). Boot 3 hit the
vendor-app wedge (see below); the reader app restart cleared it.

See [ADR 0024](../docs/adr/0024-a-remote-update-is-undone-by-what-it-cannot-replace.md)
for why only the daemon binary changes over the air.

## Reader-API health and wedge recovery

The CS463 vendor app can come up **answering every `/API` request with HTTP 200
and an empty body**. When it does, the radio keeps reading, systemd says
`active`, the daemon stays on the broker, and no reads reach the cloud. Clean
reboots have caused it as well as power cuts. GlassFish's classloader throws
`NullPointerException` in `WebDirContext.lookupFromJars` on every request. The
daemon detects this itself and recovers from it.

### Probe
Every 30 s the daemon sends `GET /API?command=directIOInput&username=…&password=…`.
It is sessionless, so it never takes the reader's single session slot (a
`command=login` probe would). It mutates nothing, and it goes through the same
servlet path that fails. **The reply is judged on its parsed body, never on its
status code:**

| `api` | Means |
|---|---|
| `healthy` | `<CSL><Command>directIOInput</Command>` with `<Input …/>`, or with `<Error …/>` (a wrong password still means the servlet is serving, and no restart fixes a credential) |
| `degraded` | a 2xx that is empty, unparseable, or names another command. **This is the wedge.** |
| `unreachable` | no connection, or a non-2xx (nginx answers 502 while GlassFish is down or still deploying) |
| `unknown` | not probed yet |

Detection rests only on `/API` content. It does not scrape `lookupFromJars` from
the log, and a slow broker connection after a boot is not a wedge.

### Recovery ladder
`/API` unhealthy for **6 min** without a break (`READERD_WEDGE_AFTER`; a boot
takes about 3 min to serve) marks the reader `wedged`. Then, once per episode:

1. **Restart the vendor app.** `systemctl stop embeddedglassfish`, then SIGTERM
   whatever is left in the unit's cgroup, then SIGKILL after 30 s, then `start`.
   `systemctl restart` alone is not enough here. The vendor init script stops
   only the pid in a pidfile that is not always written, and the generated unit
   is `KillMode=process` with no main pid, so a plain restart can start a second
   java beside the first. If a process survives SIGKILL, the daemon does not
   start the app.
2. **Still unhealthy 6 min later: a clean reboot.** The daemon records the
   reboot, publishes the retained status offline with `reason: "auto-recovery"`,
   then runs `sync` and `systemctl reboot`. It never power-resets.

**Boot-loop cap:** at most **2** automatic reboots, counted in
`/opt/trakrf/recovery/auto-reboots.json`, which survives the reboots it counts.
The count resets after **1 h** of continuous health, measured on the process
clock. It is not a wall-clock window, because the CS463 RTC has booted at 2019
before NTP corrected it, and a timestamp window would then expire every entry.
Past the cap, or if the file cannot be read, the daemon stays up and reports
`auto_reboots_exhausted: true`, and a person decides.
A new daemon process reports `false` until its own reboot step is due again.

**A daemon restart does not start the 6 min again.** At each unhealthy probe
the daemon saves the start of the window and the step reached in
`/run/mqtt-rpcd/episode.json`, and a new daemon process goes on from there. The
time the daemon was down counts as unhealthy time, but the new process acts only
after two failed probes of its own. `/run` is RAM under
systemd, and the file carries the boot id for a reader where it is not, so a
reboot always starts with a full window. Its times are seconds of uptime, not
wall-clock time. The first healthy probe deletes it.
A new process starts a new window instead when the file cannot be read, is from
another boot, or has had no unhealthy probe for longer than 90 s (3 probe
intervals). An automatic restart is normally shorter. After a longer stop the
step is dropped too, so recovery begins again with the app restart. If the file
cannot be written, recovery still runs, as long as the daemon stays up for it.

Every unhealthy → healthy transition (two or more failed probes) re-runs the
golden-config reconcile, because an app restart stops inventory and the
reconcile re-arms it.

`READERD_AUTO_RECOVERY=false` keeps the probe, the status and the reconcile
retry, but takes no recovery action. Use it on a bench that has to hold a wedge
for diagnosis.

If systemd refuses the reboot, the reader is still up: the daemon republishes
the status online and tries again after the next window.

### Reboot and shutdown (`Reader.Reboot`, `Reader.Shutdown`)
A clean reboot or power-off an operator asks for over the broker, for a reader
with no SSH. A reboot is the known fix for the vendor-app wedge; a shutdown
before planned power work avoids the unclean power cut that causes it.

```sh
MQTT_URL=… mqtt-rpcctl reboot   -base trakrf.id/cs463-212 -yes
MQTT_URL=… mqtt-rpcctl shutdown -base trakrf.id/cs463-212 -yes   # back only after an on-site power-cycle
```

1. The daemon logs the request (`requested_by`, the reply topic, `asked_at`) and
   replies `{action, in_ms: 2000}`.
2. 2 s later it publishes the retained status offline with `reason: "reboot"`
   or `"shutdown"`, then runs `sync` and `systemctl reboot` or
   `systemctl poweroff`. Never a power reset. systemd then stops the daemon,
   whose stop drives every output off and keeps the reason on the status.
3. One owner at a time takes the reader down. A second request while one is
   under way, or while an automatic recovery reboot is announced, is refused
   (`-33003`, "already going down"). An automatic recovery reboot that comes
   due inside an operator's 2 s does not reboot and does not count against the
   cap, so a requested shutdown stays a shutdown.
4. A request while a `Daemon.Update` is downloading or installing is refused
   (`-33003`), and a `Daemon.Update` while the reader is going down is refused
   (`-33002`). A new build on probation can still be rebooted: the guard
   counts the start and rolls back across it, and a reboot is the fix for a
   build that cannot commit (a read-only filesystem, for one).
5. If systemd refuses, the status goes back online and a retry is accepted.

The daemon never serves a **retained** request on `<base>/rpc`: the broker
would hand it back on every reconnect, and a retained reboot would loop the
reader. It logs "retained rpc request dropped". Clear one with an empty retained
publish to the topic (`mosquitto_pub -r -n -t <base>/rpc`); the live daemon
gets that empty frame too and logs it as an unparseable request, harmlessly.

After a reboot the daemon is back on the broker in about half a minute (see
"Boot entropy" above). A daemon from before the hardware RNG credit took 2–7 min.

### Status document (retained `<base>/status`)
```jsonc
{"online": true, "at": "2026-11-08T17:40:00Z", "version": "v1.5.0-330-g…",
 "daemon_starts": 1,                              // since the reader booted; absent when not known
 "health": {"api": "degraded", "since": "2026-11-08T17:31:00Z",
            "detail": "http 200 with an empty body", "wedged": true,
            "recovery": "app_restart",            // or "reboot"; absent while healthy
            "auto_reboots": 1, "auto_reboots_exhausted": false,
            "golden_config": "pending",           // "applied" | "pending" | "off"
            "cloudserver_fault": "cleanSession is false; golden is true",  // absent when clean
            "antenna_faults": [{"antenna": 3, "code": "0309", "detail": "Reverse Power Too High – may be antenna mismatch",
                                "reflected_dbm": 31.7, "threshold_dbm": 24}],               // absent when none
            "power_reduced": [{"antenna": 4, "requested_dbm": 30, "applied_dbm": 27}],     // absent when none
            "antenna_check_error": "reader busy",  // the check failed twice running; the two lists are the last known
            "session": "locked_out", "session_held_by": "127.0.0.1"}}  // absent after a good login
// before a planned outage, and after it via Stop. reason is "auto-recovery"
// (the daemon's own), or "reboot" / "shutdown" (Reader.Reboot / Reader.Shutdown):
{"online": false, "reason": "auto-recovery", "version": "…", "health": {…}}
// MQTT Last Will (the daemon died without Stop):
{"online": false}
```
`daemon_starts` counts the daemon's starts since the reader booted, this one
included (`/run/mqtt-rpcd/starts.json`). Each new process publishes it when it
connects, so a number that keeps growing is a daemon in a restart loop. An
update, a broker login rotation or an operator's restart adds one.

`cloudserver_fault` lists what is wrong with the golden CloudServer the
reader's own app publishes through. A trust bundle CSL cannot use, or a broker
chain that does not reach the bundle's first certificate, stops reads. Drift
from qos 0, cleanSession or TLSv1.2 is listed too. The rules and the reasons
for them are in `deploy/edge/mqtt-rpc/README.md` ("The golden CloudServer").
The entry is re-checked on every probe, independently of `/API`, and the chain
on every broker handshake.

`session` is `locked_out` while the reader refuses the daemon's login because a
session of its user is held: the reader allows one session for each user.
`session_held_by` is the address that holds it. Nothing that needs a session
works during that time: the reconcile, the heartbeat step, a profile write.
Reads and the outputs continue. If the holder is the daemon's own user at the
reader itself, the session is one the daemon lost (its login timed out and the
reader completed it later). The daemon then forces a logout, which ends every
user's session, and logs in again. If that does not help, it waits 5 minutes
before the next forced logout, or 1 minute if the forced logout or the login
after it gave an error. It does not log out a session from another address,
unless the daemon has the inventory event stopped: the holder logs out, or an
operator sends `"force": true` with `Reader.GetOperProfile` or
`Reader.SetOperProfile`.

It is published when the health changes and on every reconnect, and not on
every probe. To read it: `MQTT_URL=… mqtt-rpcctl status -base <base topic>`
prints the retained document, and `-watch` prints one line per change.

---

## Remote update (`Daemon.Update`, TRA-1317)

Customer readers have no SSH; they are reachable only through the broker. So
after one SSH install (`deploy/edge/mqtt-rpc/install.sh`) every later daemon
build arrives over RPC, and a bad build must never strand the reader.
Why the rollback is a separate never-updated script, and why commit ignores
reconcile: `docs/adr/0024-a-remote-update-is-undone-by-what-it-cannot-replace.md`.

### Flow
1. **Request.** `Daemon.Update {version, url, sha256, signature}` — in practice a
   release's `manifest.json`, relayed by the backend
   (`POST /api/v1/scan-devices/{id}/reader-software/update {version}`) or sent by
   `mqtt-rpcctl update -manifest <url>`.
2. **Verify before touching anything** (refused with `-33002` otherwise): version
   format, `https://` URL, not the running version, an Ed25519 signature over
   `trakrf-mqtt-rpcd-release-v1\nversion=<v>\nsha256=<hex>\n` by a key compiled into
   the running binary, the rollback guard and its timer installed, no update
   already in flight or on probation. The reply goes out here.
3. **Install.** Download (https only, redirects included, 64 MiB cap) into
   `versions/`, hash, compare, fsync. Write `update/pending {target, from}` —
   arming the guard — then swap the `mqtt-rpcd` symlink atomically and exit;
   systemd restarts onto the new version. The new binary is **never executed** to
   check it: mqtt-rpcd has no flags, so running it starts a second daemon.
4. **Probation → commit.** The new daemon sends itself `Reader.GetCapabilities`
   through the broker (to its own `<base>/rpc`, reply to `<base>/selftest`) every
   30 s. Once it has been up 3 minutes and answers an RPC through the broker —
   that one or any cloud RPC — and its own updater preflight passes, it commits
   (removes `pending`). The uptime floor catches a build that connects and then
   crashes (a crash resets it, so the start count rolls it back) or wedges (the
   answers stop, so the tick count does).
   The commit criterion is deliberately **not** "reconcile succeeded": a wedged
   vendor app (`/API` answering 200 with an empty body) would otherwise roll back
   the very build sent to fix it.
5. **Rollback** is the guard's job, not the daemon's — a broken build cannot be
   trusted to undo itself. `deploy/edge/mqtt-rpc/mqtt-rpcd-guard` (POSIX sh,
   installed only by `install.sh`, never updated over the air):
   - `ExecStartPre` counts starts while pending; more than 5 = crash loop.
   - A 5-minute timer counts ticks while pending; 4 = no commit. Every start
     resets the tick count, so each boot gets the full 15–20 min — enough for the
     ~7 min first broker connect after a boot.
   - Either repoints the link at `from` and, only once the link has verifiably
     moved and been synced, deletes the failed version, records `update/last` and
     restarts. If the link cannot be moved, nothing is deleted or recorded and
     `pending` stays armed for the next run; a rollback interrupted mid-way
     resumes. Commit and rollback both claim `pending` by rename, so exactly one
     wins.
   - If `from` is no longer installed, it falls back to the newest other
     installed version. With nothing else installed the failed build stays
     live, unguarded.

`update/last` is reported in `GetCapabilities().daemon.update`:
`committed`, `rolled_back` (`error`: `crash_loop` | `no_commit` | `manual`,
with `_fallback` when it fell back past a missing `from`), `unguarded`
(`<why>_no_from`: the target is live and nothing was left to roll back to) or
`failed` (nothing replaced). The guard does not restart a build it leaves
`unguarded`, so the running daemon reports it as soon as `pending` is gone,
not on its next start. A guard installed before `unguarded` existed records
`failed` (`<why>_no_from`) for the same case, and the daemon reports that too;
a reader keeps its guard until `install.sh` runs again.

Downloads trust the reader's CA bundle plus Mozilla roots embedded in the
binary (`golang.org/x/crypto/x509roots/fallback`), so every update refreshes
them; the firmware bundle itself is never updated. The updater never reads or writes
`/opt/trakrf/mqtt-rpcd.env` — it holds the only on-device copy of the reader
password.

### Releases
`.github/workflows/mqtt-rpcd-release.yml` (manual dispatch) tests, cross-builds
`linux/armv7` static, signs, and publishes a GitHub **prerelease**
`mqtt-rpcd-<version>` with `mqtt-rpcd-linux-armv7` and `manifest.json`.
`<version>` is `git describe --tags --match 'v[0-9]*'` of the built commit.
`mqtt-rpcctl sign` refuses a binary whose `-X main.version` (read from its Go
build info) is not the version being signed, so release builds must not use
`-trimpath`, which drops that info.
The backend resolves versions under `MQTT_RPCD_RELEASE_BASE_URL` (default
`https://github.com/trakrf/platform/releases/download`).

**Release rule:** a build goes to customer readers only after it has itself
updated a bench reader (cs463-212) to a newer build. Commit proves the new build
connects; only that step proves its *updater* works.

### Signing keys
Two Ed25519 keys are compiled in (`internal/update/keys.go`); a release signed by
either is accepted.
- `ci-2026-11` — private half is the GitHub Actions secret
  `MQTT_RPCD_SIGNING_KEY` (base64 seed). Signs every CI release.
- `offline-2026-11` — private half lives offline (password manager), never in CI.
  It signs a release if the CI key is lost or compromised.

**Rotation:** ship a build trusting `{old, new}` signed by the old key; once every
reader runs it, ship one trusting `{new, offline}` signed by the new key.
`mqtt-rpcctl keygen` makes a key pair.

**Rotation is not revocation.** Downgrades are allowed and every release stays
public, so whoever holds a retired key *and* can publish on the broker can
replay an older genuine release that still trusts that key, then install a build
signed with it. Dropping a key from the list only retires it for honest use.
Revoking a compromised key needs a further build with a rollback floor (a
minimum version or a key epoch) — not implemented. The release URL is not
signed either, so a replayed manifest can point the reader's download at any
https URL; the download is hashed and fails closed, but the reader does make the
request. Broker publish rights are therefore part of the trust boundary.

### Recovery, cheapest first
1. Automatic: the guard (above).
2. Over RPC: `Daemon.Update` to any other signed version — downgrades allowed.
3. SSH from the reader's LAN: `deploy/edge/mqtt-rpc/rollback.sh <host> [version]`
   (on the reader: `/opt/trakrf/mqtt-rpcd-guard list|rollback <version>`). The
   newest 3 versions are retained, plus the active and previous ones.
4. On site, no developer: `ssh recover@<reader-ip>` runs
   `mqtt-rpcd-guard recover`: fetch the newest release from GitHub (hash-checked,
   not signature-checked), switch to it, reboot cleanly. See
   `deploy/edge/mqtt-rpc/README.md`.
5. `install.sh` again.
