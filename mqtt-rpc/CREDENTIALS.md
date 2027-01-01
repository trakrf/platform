# Broker credentials (mqtt-rpcd)

The daemon can move its reader onto a new broker login over RPC, without the
password passing in the clear and without leaving the reader on a login that
does not work.

## The credential key

A new broker password must reach the reader without passing in the clear: anyone
holding the shared broker login can subscribe to every reader's `rpc` topic.

- On first start the daemon creates an X25519 keypair. The private key is
  `/opt/trakrf/credential/key` (32 raw bytes, mode 0600, owned by root, which
  runs the daemon). It survives restarts and updates.
- `Reader.GetCapabilities` reports the public key, base64, at
  `daemon.credential_pubkey`. It is absent when the key could not be loaded;
  the daemon still starts.
- The sender seals the password with NaCl's anonymous sealed box
  (`crypto_box_seal`; Go `golang.org/x/crypto/nacl/box.SealAnonymous`) and sends
  it base64. Only this reader's daemon can open it.
- A missing or unusable key file is replaced with a new key, logged as
  `created a new credential key`. Fetch the public key again before sealing: a
  password sealed to the old key no longer opens.
- On every start the daemon also writes the public key, base64, to
  `/opt/trakrf/credential/key.pub`, so it can be read over SSH.

## `Daemon.RotateCredential`

```
Daemon.RotateCredential(params={username, sealed_password, request_id?})
  → {rotated: true, username, at}
```

A request for the login the reader is already on, such as a retry after a
lost reply, answers `rotated: false` at once and changes nothing.

Listed in `supports[]` only when the daemon has both its key and a way to save
the reader's login. A CS463 has the second when its broker login comes from the
reader's CloudServer entry. With `READERD_BROKER_URL` set the login is in the
environment, and the method is not advertised and answers "unsupported method".

When it can run, the daemon:

1. **Opens** the password with its key.
2. **Tests** the new login on a connection of its own (client id
   `<rpc client id>-credtest`, same broker and trust bundle), for at most 15 s.
   The broker accepts a subscription it will never deliver on and drops a
   publish it does not allow, both without an error, so the test passes only if
   the login's own messages come back to it:
   - a `Reader.GetCapabilities` with no reply topic on `<base>/rpc`, which the
     daemon must read on that login (the live daemon receives it and answers
     nobody);
   - a message on `<base>/credtest/<nonce>`, for writing and reading in the
     reader's subtree, where the daemon publishes its status and self-test.

   It never publishes to `reads` or `status`.
3. **Saves** the old login aside in `/opt/trakrf/credential/previous` (mode
   0600; it holds the old password), then the new login where the reader reads
   it. If only the directory sync after saving `previous` fails, the file is in
   place: the daemon logs a warning and goes on.
4. **Replies**, then restarts onto the new login 2 s later. The restart drives
   every output off, as a daemon update does.

The reply is published from a goroutine once the test finishes, so a slow test
never holds other requests. A rotation never starts while another one runs, the
last one is unconfirmed, the reader is going down, or a daemon update has not
settled. It checks the last two again after the test, and from then until its
restart it holds the reader's going-down claim: a reboot, shutdown or
`Daemon.Update` asked for in that time is refused, as is a `Daemon.Update`
while the test runs. After the restart a `Daemon.Update` stays refused until
the new login is confirmed or the old one is back: a rollback restarts the
daemon, and that would stop the download.

Refusals are error `-33004` and leave the reader on its old login. The message
says why, e.g. `credential rotation refused: test connection failed: …`. A
failure to save the new login is replied without its detail, which goes to the
reader's log: the reader's own app can echo what it was sent.

### After the restart

The restarted daemon is on probation, as after an update. Two things confirm
the new login and delete `previous`:

- the daemon answers an rpc: it sends itself a `Reader.GetCapabilities` through
  the broker;
- the reader's own app publishes on it: the daemon subscribes to the entry's
  own topic for the length of the probation and waits for one message that is
  not retained. That topic is `<base>` or `<base>/reads`: the `/reads` suffix
  is optional, and commissioning sets `<org>/<place>` without it. A tag read counts. So does the app's MQTT heartbeat, which
  commissioning turns on, every 30 s on the same topic.

If either is missing after 60 s (`READERD_CRED_SWITCH_TIMEOUT`, a Go duration),
the daemon saves the old login back and restarts onto it; the status
document's `error` says which. If the daemon came back on the old login, it
runs no probation: it saves the old login again, and then records the rotation
as rolled back (see "How a CS463 saves the login"). If the
daemon came back on neither login, because the entry was changed in the web UI
meanwhile, it runs no probation and leaves that login in place: the rotation is
recorded as rolled back, and `error` says the login was changed outside the
rotation.

If the old login cannot be saved, because the reader's app is down, the daemon
stays up and tries again every 60 s (the same setting) until it is saved. The
status document stays `pending`, and its `error` says that the old login is not
back yet. The daemon does not restart to try again: that would start the health
monitor's wedge timer from zero each time, so the app would never be recovered.

The 60 s are not judged while the reader's own app is still starting. After a
power cut the daemon is up about a minute before the app, which until then can
neither publish nor take the old login back. The daemon waits until the
reader's API has been healthy for a full 60 s, then rolls back if a proof is
still missing. It puts the timeout off at most five times, so a reader whose
API never settles is judged all the same.

The second proof is the only one that sees a login without write on
the reads topic: the broker drops each read without an error, and the reader
logs every publish as sent. A reader with no heartbeat and no tag in range has
nothing to publish, so its rotation is rolled back.

### How a CS463 saves the login

The daemon changes the username and password of the `TrakRF mqtt-rpc MQTT
Server` entry through the web UI's own Modify form (`/CloudServerDetail`), as
its web user, which needs the `CloudServer=3` right. It sends every other field
back as it was served. Then it reads `/opt/EmbeddedGlassFish/config/CloudServer`
and counts the write only if the entry carries the new login and nothing else
in the file changed; otherwise it puts the old login back the same way. The
file decides both times, not the reader's reply: a write whose reply was lost
still counts once the file shows it, and a put-back that was acknowledged does
not count until the file shows the old login.

One other change counts as none: an empty `region` on that entry that comes back
with a value. `commission.sh` creates the entry with no region, and the form has
no empty choice, so the first save sends its first one (`af-south-1`). A region
that was set must still not change.

A save that got no answer is not a refused one: the reader's app may still
apply it later. With the file unchanged, it counts as refused only once the app
has answered the put-back.

If the file does not show the old login after the put-back, or neither the
save nor the put-back got an answer, the reader's login is in doubt: the
rotation is refused and the old login stays kept aside. The daemon does not
restart, because a restart needs an entry it can read. It stays connected on
the old login and puts it back as a rollback does, every 60 s until the file
shows it, and only then restarts.

If the daemon stops after it kept the old login aside, and starts again on the
old login, it did not see the new login saved. The reader's app may still
complete that save. So, 2 s after its start, the daemon saves the old login
again, and forgets the kept-aside login only once that save is done. If the
save fails, it tries again every 60 s (the switch timeout). Before each try it
reads the entry. If the entry shows a login that is neither the old nor the new
one, the daemon leaves it there and ends the rotation: the status is
`rolled_back`, and `error` says the login was changed outside the rotation.
Until then the status document stays `pending` with an `error`, and another
rotation or a `Daemon.Update` is refused. It does not restart: it is on the old
login already.

That save can fail for ever, for example when the web user lost the
`CloudServer=3` right. Correct the cause first. If that is not possible, end
the rotation by hand over SSH (these steps are not tested on a reader):

1. Stop the daemon: `systemctl stop mqtt-rpcd`. While it runs, its next try
   can undo a rotation that starts after step 3.
2. Check that the entry in `/opt/EmbeddedGlassFish/config/CloudServer` shows
   the old login. If it does not, skip step 3.
3. Delete `/opt/trakrf/credential/previous`.
4. Start the daemon: `systemctl start mqtt-rpcd`.

If you did step 3, the status document then shows the `pending` state until
the next rotation.

A rollback puts the old login back by a path of its own. It never writes the
failed login again, another changed field does not undo it, and it sends the
save even when the file cannot be read: the reader's app saves the entry from
its own copy. The login kept aside is the one saved in the entry when the
rotation started, which is not always the one the daemon connected with.

If the old login is back but another field of the entry is not as it was, the
rotation is refused and the error in the reader's log says what differs. The
daemon cannot repair it, because the form sends that field back as the reader
serves it: correct the entry in the reader's web UI.

The reader's app acts on a Modify by itself: it closes its MQTT client and
connects with the new login. No restart of the app, event toggle or reboot is
needed. An edit of the file alone is never picked up.

Measured on a CS463 against a plaintext broker on the same network, with a tag
in range:

| Step | Time |
|---|---|
| Reader's app: old connection closed to connected on the new login | 0.4 to 0.5 s; reads in between are queued and sent |
| Daemon: off the broker for its restart | about 6 s |
| Request to `confirmed` | about 12 s |
| A login without write on the reads topic: reads lost until the rollback | about 68 s (the 60 s probation, then the switch back) |

The form's reply does not wait for the reconnect. A TLS broker adds its
handshake to the first row: 0.65 s on the same network, about 8 s to a remote
one.

The retained status document carries the most recent rotation:

```json
"credential": {"username": "cs463-212-b", "state": "confirmed", "at": "2026-12-15T18:02:11Z"}
```

`state` is `pending`, `confirmed` or `rolled_back`. A rollback adds `error`,
and so does a `pending` whose old login is not back, or not confirmed, yet. It is kept in `/opt/trakrf/credential/last.json` across restarts. Passwords are
never logged, replied or put on the status document.

### What the broker must allow a reader's login

The test and the probation prove only what the reader can check alone: read
`<base>/rpc`, and write and read under `<base>/`, the reads topic included
(`<base>` itself when the entry's topic has no `/reads`). The daemon's update self-test
already assumes a login may publish to its own `rpc` topic.

Today the daemon publishes each reply to the caller's topic (`trakrf-cloud/…`,
`trakrf-cli/…`), which neither check covers. Reader logins are not to get
write there: one reader could then forge replies to RPCs sent to another. The
plan is to move reply topics under the reader's own subtree
(`<base>/rpc/reply/…`), with the daemon refusing a reply topic outside its
base; the test then covers replies too. Until then, a login without write on
the callers' topics passes the test and is confirmed, yet its replies to the
cloud are dropped.

## From the command line

### Record the reader's key first

The key the reader advertises comes over the broker. While a login that may
publish anywhere still exists, its holder could answer first with their own
key and read the new password. So the sender seals only to a key recorded for
the reader beforehand, read over SSH:

```sh
echo "trakrf.id/cs463-212 $(ssh root@cs463-212 cat /opt/trakrf/credential/key.pub)" >> known-keys
```

The file holds one `<base topic> <public key>` per line; blank lines and `#`
comments are skipped, and a base listed with two different keys is refused. A
reader whose key really changed (its key file was lost) is recorded again the
same way, never from what it reports over MQTT.

### Rotate

```sh
MQTT_URL=mqtts://user:pass@broker:8883 \
  mqtt-rpcctl rotate-credential -base trakrf.id/cs463-212 -username cs463-212-b \
    -known-keys known-keys < new-password
```

`-expect-key KEY` takes one reader's recorded key instead of `-known-keys`;
one of the two is required. The command asks the reader for its key and keeps
listening 2 s after the first answer. It refuses, sending nothing, when the
key differs from the recorded one or when two different keys answer: the real
daemon always answers, so a forged answer shows up as a second key. Then it
seals the first line of stdin to the key and waits up to 30 s for the reply.
The password is never taken as a flag.

## Integration test

`internal/readerd/credtest_integration_test.go` runs against a real Mosquitto
loaded with `internal/readerd/testdata/mosquitto` (test-only logins `it-a`,
`it-b`, `it-c` and `it-cloud`, password `it-pass-<name>`). It is skipped unless
`MQTTRPC_IT_BROKER` names the broker:

```sh
docker network create mqttrpc-it
docker run -d --name mqttrpc-it-broker --network mqttrpc-it \
  -v "$PWD/internal/readerd/testdata/mosquitto:/mosquitto/config:ro" eclipse-mosquitto:2.1.2-alpine
docker run --rm --network mqttrpc-it -e MQTTRPC_IT_BROKER=mqtt://mqttrpc-it-broker:1883 \
  -v "$PWD:/src" -w /src golang:1.26 go test -run Integration ./internal/readerd/ ./cmd/mqtt-rpcctl/
```

It rotates `it-a` to `it-b` and confirms it after the restart, then refuses
`it-c`, which cannot read its `rpc` topic, and checks the reader stays on
`it-b`. It also has a forger answer GetCapabilities ahead of the daemon, and
checks `rotate-credential` sees two keys and refuses.
