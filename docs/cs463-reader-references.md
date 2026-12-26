# CS463 reader references

Vendor documentation for the CSL Intelligent Fixed Reader family (CS463), which
the `mqtt-rpc` on-reader daemon drives.

## Checked in here

- **`CSL_Intelligent_Fixed_Reader_Network_HTTP_API.pdf`** — the `/API` command
  surface (V1.4). Section 8 "IO Management" covers the GPIO commands. Checked in
  because the CS463 work repeatedly needs command-level detail that exists
  nowhere else in this repo, and the vendor's download URLs have moved before.

## Upstream — start here

**All CSL manuals:**
<https://github.com/cslrfid/CS463-CS203X-Product-Downloads/tree/main/Manuals>

That directory is the canonical source and covers the whole reader family. We
check in only the HTTP API PDF above; everything else is large and needed a
chapter at a time. Notable contents:

| Folder | What it's for |
|---|---|
| `1 - User Manual` | Hardware. **§5.13** GPIO pin/function table, **chapter 6** GPIO Ports Connection Guide |
| `3 - CSL HTTP API` | The `/API` command surface (same doc as the PDF here) |
| `4 - TCPIP Network Specificatoins` | Low-level network protocol *(vendor's typo, not ours)* |

**Read chapter 6 of the User Manual before wiring anything.** Worked examples 1
and 3 establish GPO polarity — see below.

**HTTP API demo app** — <https://github.com/cslrfid/CSL-HTTP-Demo>
(`CS463_HL_CS/CS463_HL_API.cs`). The reference implementation, and the fastest
way to resolve ambiguity about parameter names. It documented `directIOOutput`
and `importTagGroupCSV` more clearly than the manual did.

### Other CSL product families

CSL publishes a downloads repo per product line, same layout:

- **CS463 / CS203X** — fixed readers.
  <https://github.com/cslrfid/CS463-CS203X-Product-Downloads>
- **CS108** — handheld. **Already supported in this monorepo.**
  <https://github.com/cslrfid/CS108-Product-Downloads>
- **CS710S** — next-generation handheld, newer Impinj module.
  <https://github.com/cslrfid/CS710S-Product-Downloads>

**Fixed readers and handhelds take completely different paths through this
codebase** — they share no transport, no adapter, and no protocol code:

| | Fixed (CS463) | Handheld (CS108) |
|---|---|---|
| Lives in | `mqtt-rpc/` on-reader daemon + backend | `frontend/src/worker/cs108/` |
| Runs on | the reader / the server | the browser, in a web worker |
| Transport | HTTP `/API` + MQTT JSON-RPC | binary packet protocol over the worker bridge |
| Contract | `readerrpc` | `BaseReader` / comlink bridge |

So nothing in the `cs463` adapter is reusable for a handheld, and vice versa.
Adding **CS710S** would most likely extend the *worker* side alongside
`cs108/` — its packet protocol is the thing to compare, not this package.

## Facts worth knowing before you read either

**The GPO is a polarized switch, not a symmetric dry contact.** Current must
enter `GPO(+)` and exit `GPO(−)` — for GPO1, in at pin 4 and out at pin 14. Both
worked examples in chapter 6 show it this way.

Wired backwards, an internal body diode is forward-biased and conducts
continuously — regardless of the commanded state, and **even with the reader
powered off**. The usual checks are blind to it: a continuity test reads
open/closed correctly because the meter's test voltage sits below the diode's
forward threshold, and a manual jumper across the pins works fine because a hard
short bypasses the diode. The diagnostic that finds it is measuring the output
with the reader unplugged; a path that still conducts is passive.

**`directIOOutput` / `directIOInput` are sessionless.** They authenticate inline
and bypass the reader's single-root-session lock, so they work while an operator
has the web UI open. The session-bound equivalents (`runIO_output`,
`runIO_input`) do not.

**GPIO connector pinout** (user manual v2.1 §5.13; HD15 / DE-15):

| Function | (+) | (−) | Isolation |
|---|---|---|---|
| GPO1 | Pin 4 | Pin 14 | full |
| GPO2 | Pin 3 | Pin 13 | full |
| GPO3 | Pin 10 | **Pin 8** | (−) shared with GPO4 |
| GPO4 | Pin 9 | **Pin 8** | (−) shared with GPO3 |
| GPI1 | Pin 2 | Pin 12 | (−) shared with GPI3 |
| GPI2 | Pin 1 | Pin 11 | (−) shared with GPI4 |
| GPI3 | Pin 7 | Pin 12 | (−) shared with GPI1 |
| GPI4 | Pin 6 | Pin 11 | (−) shared with GPI2 |
| +12 V | Pin 5 | Pin 15 (`+12VGND`) | full |

**GPO3 and GPO4 share Pin 8.** The switches are still independent — verified on
cs463-212 with GPO3 commanded on: Pin 10 ↔ Pin 8 closed, Pin 9 ↔ Pin 8 open. But
anything that returns both channels through Pin 8 will couple them, so put
per-channel components in series with the `(+)` pin, which is never shared.

All GPOs are **Normal Open on power-up**. Maximum 2 A, opto-isolated switches
with an internal resettable fuse. Manual §6.2 asks for a series resistor sized
`V / 2 A` so a shorted load cannot damage the switch.

**Measured GPO characteristics** (cs463-212, 2026-07-25, GPO2 via 4.7 kΩ from a
23.88 V supply):

| | |
|---|---|
| On-state drop | **0.004 V** at 5.08 mA (`R_on` ≈ 0.79 Ω) |
| Off-state leakage | ≈ **17 MΩ** |

The on-state drop is negligible for low-current signalling — worth knowing when
budgeting headroom for anything driven through a GPO, because the reader
contributes essentially nothing. The manual does not specify either figure.

**Verified GPIO mapping on cs463-212** (sysfs, readable over SSH — useful for
programmatic verification without hardware indicators):

| Function | sysfs line |
|---|---|
| GPO1 | `gpio205` |
| GPO2 | `gpio2` |
| GPO3 | `gpio175` |
| GPO4 | `gpio176` |
| GPI 1–4 | `gpio203`, `gpio46`, `gpio7`, `gpio8` |

The same map holds on the Frederick units (checked on `cs463-8405de`). The lines
are exported `out` at boot, `active_low=0`, `root:root 0644`.

**Writing the value file drives the physical output with no vendor app
involved** — confirmed by eye on cs463-212 GPO2, 2026-11-08. mqtt-rpcd runs as
root and uses this for every OFF, so an off lands while `/API` is wedged. It
never exports a line or writes an ON this way.

**`directIOOutput` acks before the pin moves.** The vendor queues the write to
a single `GPIOController_WorkerThread` and applies it about 30 ms after the
`<Ack>` (`writeOutputPort … State n` in `CS463System.log`). A sysfs write made
inside that window is overwritten by the queued one. A reader with live tags
and an output device also has the cloud writing the same pins; take the tags
away before reading anything into a sysfs value.

**Reader power.** 12 V DC via an externally-threaded 5.5 × 2.5 mm barrel jack
(the supplied adapter carries the mating female collar — the manual says *"When
using AC adaptor, please remember to screw tight"*), **or** PoE+ 802.3at from a
30 W port. Both appear on the unit's label. The manual gives no DC input voltage
range.

## The CS203X

The same user manual covers it (§4.3, §5.1.3, §5.2.2, §7.2): an integrated
reader with one internal antenna and one external port, Ethernet only, IP68,
PoE+ or 12 V DC, the same factory address. It runs the same vendor software as
the CS463. What a bench unit showed (web application 1.4.92, RFID firmware
2.6.47; the CS463s here run 1.3.23 and 2.6.38):

- **The antennas are ports 3 (external) and 4 (internal).** There is no port 1.
  The factory event is described as "Internal Antenna (Port 4)".
- **`getReaderStatus` names the model** (`<Model name="CS203X-2 "/>`, and
  `CS463-2` on a CS463) and the serial number, with no session.
- **The vendor app keeps one config file per model and reads its own.**
  `/opt/EmbeddedGlassFish/config/` holds `EventListCS463`, `EventListCS203X` and
  more, with the same split for `OperationProfile`, `Trigger` and
  `ResultantAction`. On the CS203X the live ones are the `…CS203X` files.
- **The Default Event is armed at the factory**, reading port 4 and publishing
  nowhere. A factory CS463 has no event armed.
- **More factory entities publish**: a UDP and an internal HTTP server, and a GPI
  interrupt notification that must be deleted before its server will go.
- **The vendor app stops `systemd-journald` when it starts** (about a minute
  after boot) and logs through `syslogd` to `/var/log`. A service's stdout then
  goes nowhere: `journalctl -u mqtt-rpcd` is empty. The daemon also showed one
  systemd restart after each of two boots; the cause was not established. The
  app's own log is `GlassFishServer.log`; `CS463System.log` gets
  only its start-up lines.
- **`setOperProfile` over `/API` enables the antenna it is given**, which it
  does not on 1.3.23. The web form the daemon uses instead (`OperationProfileDetail`)
  fills power and dwell by position over the ports the reader has, so it takes
  two values here, for ports 3 and 4. Ports 1 and 2 keep 30 dBm and 2000 ms in
  the profile and mean nothing.
- **The bench unit's internal antenna trips the reflected-power guard at
  30 dBm** and reads at 27. The daemon lowers it by itself ("Antenna faults" in
  `mqtt-rpc/README.md`). Why it reflects that much is not known.
- **All four GPO ports are acknowledged** by `directIOOutput`, and the same four
  kernel GPIO lines are exported as on a CS463.
- **The vendor app connects to the broker with its first read**, not at boot.
- It wedged on one boot of eight, and the daemon cleared it in about ten minutes.

The vendor's factory-default tool, for either model, rewrites the filesystem
from the recovery partition over the debug serial port:
<https://github.com/cslrfid/CSL-Factory-Default>.

## Operational: the post-power-cycle wedge

Seen on cs463-212, 2026-07-25. **A power cycle can leave the reader with a fully
healthy-looking stack and a non-functional API.**

Symptoms — every one of these read normal:

- `systemctl is-active embeddedglassfish` → `active`
- `systemctl is-active mqtt-rpcd` → `active`, MQTT connected, RPC subscribed
- `GET /` → HTTP 200

While **every `/API` command returned HTTP 200 with an empty body**, and GPO
commands silently did nothing — no `<Ack>`, sysfs pin never moved. It is not an
auth failure: a bogus command, a wrong password, no credentials, and a valid
request all return *identically empty*. A working API answers those four
differently, which is the fastest way to tell the two apart.

The boot itself was unhealthy in ways nothing surfaced: the RTC started at
**2019-04-12**, and the daemon logged `crypto/rand: blocked for 60 seconds
waiting to read random data from the kernel`.

**Recovery:** mqtt-rpcd now does this itself ("Reader-API health and wedge
recovery" in `mqtt-rpc/README.md`): it probes `/API` on content, restarts the
vendor app after 6 minutes, reboots if that fails, and re-runs its golden-config
reconcile once `/API` is healthy, so the daemon needs no restart. By hand, on a
reader with no daemon yet:

1. `systemctl reboot`. Or restart the app the way the daemon does:
   `systemctl stop embeddedglassfish`, kill whatever is still listed in
   `/sys/fs/cgroup/systemd/system.slice/embeddedglassfish.service/cgroup.procs`,
   then `systemctl start embeddedglassfish`. **`systemctl restart` alone is not
   a restart on this image:** the vendor stop script can leave the old java
   running, and a second one starts beside it.
2. Wait for `/API` to *actually answer* — roughly two minutes. **systemd "active"
   is not "serving"**, which is the whole trap.

The durable lesson: **assert on returned content, never on HTTP status or
systemd state.**

**Fetching the manual** (21 MB, not checked in):

```
curl -sL -o csl-manual.pdf \
  "https://raw.githubusercontent.com/cslrfid/CS463-CS203X-Product-Downloads/main/Manuals/1%20-%20User%20Manual/CSL-Intelligent-Fixed-Reader-User-Manual.pdf"
pdftotext -layout csl-manual.pdf manual.txt
```
