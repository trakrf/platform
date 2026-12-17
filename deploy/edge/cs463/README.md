# Commissioning a CSL fixed reader

`commission.sh` takes a factory-fresh CS463 or CS203X to a reader that publishes
reads to a TrakRF environment, one step per run:

```sh
./commission.sh <step> <reader> [args]
```

`<reader>` is the reader key: the model, then the last three MAC octets from the
label, lower case. `00:05:7B:xx:yy:zz` on a CS463 is `cs463-xxyyzz`; on a CS203X
it is `cs203x-xxyyzz`. What each step does on the reader, and how to check it by
hand, is in the runbook:
[Commissioning a CS463](../../../docs/runbooks/commissioning-a-cs463.md).

Nothing here needs a second router, the database or the cluster. The reader is
reached directly, registration goes through the platform's API, and read checks
go through the broker.

## Set up the operator machine, once

On the ThinkPad kit ([`../laptop/`](../laptop/README.md)), which is also the
bench router:

1. `sudo ../laptop/setup-host.sh packages demo-lan`. It gives the LAN bridge a
   second address, `192.168.25.1/24`, which is how a factory-fresh reader at
   `192.168.25.160` is reached. Check with `ip -4 addr show br-demo`: it must
   list both addresses, and still does after a reboot.
2. This repo, with its tags (`git fetch --tags`), and Go: `(cd mqtt-rpc && go build ./...)`
   must pass. The installer cross-builds the daemon from this checkout.
   `setup-host.sh` does not install Go: `sudo apt-get install golang-go`.
3. An SSH key: `ssh-keygen -t ed25519` if `~/.ssh/id_ed25519.pub` is missing.
4. `cp commission.env.example commission.env` and fill it in. For the kit's own
   stack: `BROKER_HOST=192.168.8.10`, `BROKER_PORT=1883`, `BROKER_TLS=false`,
   `API_URL=http://127.0.0.1:8080`, and `ORG_SLUG` the org's identifier.
5. The secrets file (`SECRETS_FILE`, default `~/.config/trakrf/reader-secrets.env`,
   mode `600`), one `NAME=value` per line: `BROKER_USER`, `BROKER_PASS`,
   `API_EMAIL`, `API_PASSWORD`. On the kit the broker credential is in
   `/srv/trakrf/secrets/.env` and the login in `/srv/trakrf/secrets/logins.passwords`.
   The login's current org must be the one `ORG_SLUG` names. Both files are
   readable only by the stack's own user, so read them with `sudo`.
6. The lease table is readable only by root. In `commission.env`, set
   `DHCP_LEASES_CMD='sudo cat /var/lib/NetworkManager/dnsmasq-br-demo.leases'`,
   and run `sudo -v` just before `first`. Without it `first` ends in "no DHCP
   lease after 90 s" with the real error hidden.

`just test-commission` runs the scripts' own checks, with no reader attached.

## One reader

| # | Step | What it does | Reader is on |
|---|---|---|---|
| 1 | `first` | `baseline`, `access`, `address_dhcp`: checks it is the reader the key says, sets its passwords, installs your SSH key, takes the factory backup, moves it to a DHCP lease | the factory address, for about 15 seconds |
| 2 | `link` | 1000 Mbps full duplex, no drops | its own address, from here on |
| 3 | `setup` | reader ID, UTC, removes everything that publishes, disables an armed factory event, creates the daemon's account | |
| 4 | `register <reader> <place> [location-key] [name]` | scan device on `$ORG_SLUG/<place>`, its scan point on the right antenna, the location | |
| 5 | `cloudserver <reader> <place>` | the broker entry the reader publishes through | |
| 5a | `heartbeat` | the vendor app's MQTT heartbeat on the reads topic, every 30 s, in its own data format (`heartBeatFlag: true`, no `tags`). The daemon adopts this heartbeat and keeps it in place from then on | |
| 6 | `seed` | the daemon's settings, then the reboot step 5 needs | |
| 7 | `install`, then `recover` | the daemon, its rollback guard, and the site's recovery login | |
| 8 | `ready <reader> <place>` | waits for `api=healthy golden=applied` | |
| 9 | `release <reader> <place>` | moves the daemon to the newest signed release over the broker, which proves remote update. For a CS203X it refuses a release cut before `READERD_MODEL` existed | |
| 10 | `health <reader> <place>`, `rpc <reader> <place>` | reads on the broker and in the platform; a control round trip, which leaves the antenna enabled at 30 dBm | |
| 11 | `address_static <reader> <ip>` | the address it ships on, when the site gives one (`NET_*` settings). This machine needs an address on that subnet to follow the reader there | |
| 12 | `poweroff` | stops the daemon, drives every output off, powers off only if each was acknowledged | |

**One factory-fresh reader at a time.** Every reader ships on `192.168.25.160`.
Plug one in, run `first`, and when it prints that the factory address is free,
plug in the next. Steps 2 onward run on each reader's own address, so several
can be in progress at once.

Every step can be run again. It finds before it creates, keeps a password it has
already generated, and never replaces a factory backup.

`./commission-one.sh <reader> <place> <location-key> "<Location name>"` runs
steps 1 to 10 and `poweroff` for one factory-fresh reader, in order. It stops at
the first step that exits with an error, pauses for the plug-in, the antenna and
the tag, and resumes from a named step with `FROM=<step>`. `health` and
`poweroff` report without failing, so read their last lines.

What to expect:

- **Wait for the vendor app, not for ping.** A reader answers ping about a
  minute before its app does. `first` run in that gap stops with "model: not
  reported". Run it again; `commission-one.sh` waits for the app itself.
- **The reader key is lower case.** A key typed off the label in capitals is
  refused.
- **`release` prints nothing for about three minutes.** It is not hung.
- **`dhcp_reserve` leaves the SSH alias on the old lease.** Once the reader takes
  the pinned address, every step fails with "No route to host" until `HostName`
  for that reader in `~/.ssh/config` is changed to the pinned address.
- **To rename a place**, run `register` with the new place, then `cloudserver`,
  `seed`, `ready` and `health`, and delete the old device and location in the
  app. `register` accepts a location key that already exists, so two readers can
  share one location.

Other steps: `output <reader> <place> <gpo-port> <name>` (an alarm output on the
reader), `gpo_pulse`, `recover_login` (logs in as a site operator would, and
reboots the reader), `dhcp_reserve <reader> <ip>` (pins the bench lease; applying
it drops the bench LAN for a moment), `ctl <reader> <place> <mqtt-rpcctl args>`,
and `api <reader> <command> [name=value…]` for one vendor `/API` call (stored
passwords in its reply are masked).
`follow.sh <reader>` tails the daemon's health lines across reboots, and
`reboot_cycle.sh <reader> [minutes]` reboots it repeatedly and classifies each boot.

## Secrets

`access` and `recover` generate four passwords per reader and append them to the
secrets file as `<MODEL>_<MAC6>_WEB_PASS`, `_SSH_PASS`, `_TRAKRF_PASS` and
`_RECOVER_PASS`. They are never printed. Passwords, the broker credential and
the platform token reach `curl` in a config on stdin or a file descriptor, not
on its command line, here and on the reader. The file is the only copy until
someone files them:

1. After a batch, the file is copied off the operator machine over SSH and each
   reader's four passwords go into the password manager.
2. Once the batch has shipped and the entries are confirmed, the file is removed
   from the operator machine (`shred -u`).

Until step 1 is done, losing the operator machine loses the readers' passwords.

## A CS203X

It runs the same vendor software as a CS463 and takes the same steps. What
differs, each seen on a bench unit (web application 1.4.92, RFID firmware 2.6.47):

- **Its antennas are ports 3 (external) and 4 (internal).** `seed` writes
  `READERD_MODEL=cs203x`, so the daemon arms port 4, and `register` puts the scan
  point on port 4. Without that setting the daemon arms port 1, which the reader
  does not have, and reports healthy while publishing nothing.
- **It ships with its Default Event armed.** `setup` disables it. Left on, the
  reader has two active profiles and the daemon reads the factory one.
- **Its vendor app stops the system journal when it starts**, so the daemon's log
  lines are not kept and `journalctl -u mqtt-rpcd` shows nothing. `health` says
  so. `ready` and `release` use the daemon's status on the broker instead.
- **A power change over RPC does not take.** The vendor's profile form throws on
  this version after enabling the antenna. `Reader.SetOperProfile` refuses to
  report success, so `rpc` shows an error on its first power change. Enabling
  and disabling antennas works. The profile's dwell also read back as 2000 ms,
  not the daemon's 500.
- `reboot_cycle.sh` classifies a boot from the CS463's log file, which this
  version of the vendor app barely writes to. It has not been adapted.
- It registers as device type `csl_cs463`, with model `CS203X`, until the
  platform has a type of its own.
- Its outputs: all four GPO ports were acknowledged by the vendor API.

## The testbed

`YES=1 ./commission.sh factory_restore <reader>` undoes commissioning without a
cable: it removes the daemon, its units and the recovery login, puts the vendor
config and certificates back from the reader's factory backup, and returns the
address, the DNS and both `root` passwords to factory. On the bench CS203X, six
of the seven vendor config files then matched a capture taken before anything
was changed; the seventh, the account file, holds the same accounts and the
factory password again. It is for a bench reader you want to commission again,
not for a reader with a customer's data on it.

The vendor's own factory default goes further: it rewrites the whole filesystem
from the recovery partition over the debug serial port, for either model
(<https://github.com/cslrfid/CSL-Factory-Default>, about 15 minutes).

## What has run on hardware

- Every step, on a bench CS203X, three times from factory state, against a
  broker with TLS and a plain one. (`release` ran once, before it learned to
  refuse a release that does not know the model.)
- Steps 1 to 10 and `poweroff`, on six CS463s from
  factory state, on the ThinkPad kit against its own stack. Five of them through
  `commission-one.sh`. `dhcp_reserve` on one.
- The kit's `192.168.25.1/24` address, including across a reboot.
- A commissioned CS463 with the kit's uplink off: it kept reading, and after a
  power cycle it took its lease, reconnected and read again with no internet.
- Not yet anywhere: `address_static`.
