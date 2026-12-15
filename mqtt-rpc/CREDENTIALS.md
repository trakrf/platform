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
the reader's login. **No reader has the second yet**, so this build never
advertises the method and answers it with "unsupported method".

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
while the test runs.

Refusals are error `-33004` and leave the reader on its old login. The message
says why, e.g. `credential rotation refused: test connection failed: …`. A
failure to save the new login is replied without its detail, which goes to the
reader's log: the reader's own app can echo what it was sent.

### After the restart

The restarted daemon is on probation, as after an update: it sends itself a
`Reader.GetCapabilities` through the broker. Answering any rpc confirms the new
login and deletes `previous`. If nothing is answered within 60 s
(`READERD_CRED_SWITCH_TIMEOUT`, a Go duration), the daemon saves the old login
back and restarts onto it. If the new login never landed (the daemon came back
on the old one), the rotation is recorded as rolled back at once.

The retained status document carries the most recent rotation:

```json
"credential": {"username": "cs463-212-b", "state": "confirmed", "at": "2026-12-15T18:02:11Z"}
```

`state` is `pending`, `confirmed` or `rolled_back`; a rollback adds `error`. It
is kept in `/opt/trakrf/credential/last.json` across restarts. Passwords are
never logged, replied or put on the status document.

### What the broker must allow a reader's login

The test and the probation prove only what the reader can check alone: read
`<base>/rpc`, and write and read under `<base>/`. The daemon's update self-test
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
  -v "$PWD/internal/readerd/testdata/mosquitto:/mosquitto/config:ro" eclipse-mosquitto:2
docker run --rm --network mqttrpc-it -e MQTTRPC_IT_BROKER=mqtt://mqttrpc-it-broker:1883 \
  -v "$PWD:/src" -w /src golang:1.26 go test -run Integration ./internal/readerd/ ./cmd/mqtt-rpcctl/
```

It rotates `it-a` to `it-b` and confirms it after the restart, then refuses
`it-c`, which cannot read its `rpc` topic, and checks the reader stays on
`it-b`. It also has a forger answer GetCapabilities ahead of the daemon, and
checks `rotate-credential` sees two keys and refuses.
