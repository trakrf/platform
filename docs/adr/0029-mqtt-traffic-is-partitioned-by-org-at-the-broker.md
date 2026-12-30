# ADR 0029 — MQTT traffic is partitioned by org at the broker

Date: 2026-12-17
Status: Accepted; how the broker gets the logins (rules 9 and 10) changed 2026-12-28
Tracking: TRA-857, TRA-1392

## Context

Readers, gateways and output devices of every org connect to one MQTT broker.
Topics carry the org slug, and the API requires it of a new `publish_topic`
(`validateTopicPrefix`,
`backend/internal/handlers/scandevices/scandevices.go`). That is routing, not
isolation: it constrains what is registered, not what a connected client may
publish or read.

Partitioning by org is the driving principle of the whole pipeline, not only of
the broker. Past the broker, each org has its own ingest and presence actors,
and the org is the sharding key (ADR 0028). In the database, row-level security
policies scope rows to the org. This ADR applies the same principle at the
broker, where traffic enters.

## Decision

**The broker partitions MQTT traffic by org, with ACLs.** A device can publish
and read only its own org's topics.

The rest follows from that:

- An ACL matches on topics, so **the topic names the org**: every org's topics
  sit under its slug.
- An ACL has to know who is connecting. The client chooses its client id and
  its topics, so neither proves anything. **The login names the org.**
- **One login per org is the minimum granularity, not the maximum.** A login
  never spans orgs. It may cover less than an org, down to one device.

In detail:

1. **Each org has a device login whose username is the org slug.** Its devices
   use it unless they have a narrower login of their own. After a password
   change the org's login may be named `<slug>.<name>` instead (rule 7).

2. **Every login has explicit ACL rules, and the broker has no pattern rule.**
   An org's login, `<slug>` or the `<slug>.<name>` that replaces it after a
   password change (rule 7), gets:

   ```
   topic readwrite <slug>/#
   ```

   It reads and writes under its slug and nowhere else, apart from the
   exceptions in rule 4. A narrower login is also named `<slug>.<name>`, and gets
   rules only for its part of the org's topics. A slug cannot contain a dot, so
   the name cannot be another org's. A pattern rule on the username
   (`%u/#`) would not do: it would give `acme.next` the topics under
   `acme.next/`, not `acme/`.

3. **A service is not an org.** The backend, the metrics exporter and the
   operator tools each have their own login with its own explicit rules.
   They never use an org's login, and a device never uses theirs.

4. **An org login is never granted anything outside its org's topics.** Two
   kinds of traffic are outside the slug today:
   - **Devices on an older base** (`trakrf.id/<id>/…`) move to the slug. Until
     one does, its org's login gets an explicit rule for that device's base,
     never for `trakrf.id/#`.
   - **RPC replies** go to the caller's topic (`trakrf-cloud/<inst>/reply/…`).
     They move under the device's own base. Granting devices write on
     `trakrf-cloud/#` instead would let one org forge replies about another
     org's reader. The backend then hears replies from every org, so it accepts
     one only from the base it sent the request to. The request id alone is not
     enough: it is a counter, so another org's device could guess it.

5. **A slug that names a service or a shared topic root gets no login.** Slugs
   come from the org name (`slugifyOrgName`), so an org called "TrakRF Cloud"
   would get the slug `trakrf-cloud`, and rule 2 would hand it the RPC reply
   topics. Creating a login refuses the service usernames and shared roots.

6. **Deleting an org deletes all its logins.** Deletion frees the slug for reuse
   (`SoftDeleteOrganizationWithMangle`), so a login left behind would give the
   old org's devices the new org's topics. Before the slug is freed, in this
   order:
   1. The broker has confirmed that the logins are gone, including from any copy
      it keeps.
   2. Connections still open on those logins are closed.
   3. Retained messages under the slug are cleared, once the last wills from
      step 2 have gone out. Readers leave their last status on the broker, and a
      new org with the same slug could read it. A reader's last will is retained
      too, so clearing before its connection closes would put a status back.

   The org's own logins are gone by step 3, so the backend clears the messages
   with its own service login (rule 3).

   Nothing gives the confirmation in step 1 yet. Until something does, the slug
   of a deleted org that has ever had a login stays reserved. The confirmation
   must also hold for later passes: the sidecar (rule 9) reads the primary
   database, because a lagging replica could bring a deleted login back.

   Renaming an org does not change its slug, so it needs nothing here.

7. **A password changes by overlap.** A username has one password, so after a
   change in place, every device using it fails at its next reconnect until it
   has the new one, and the broker cuts their open connections as soon as it
   reloads. Instead the org gets a second login for the duration,
   also named `<slug>.<name>`, with an explicit rule for all of the org's
   topics. Devices move one at a time, then the old login is deleted and the
   second one becomes the org's login. Recreating `<slug>` at that point would
   mean moving every device twice, and some devices cannot roll back a failed
   move. The next password change can go back to `<slug>`.

8. **A login belongs to one environment.** Each environment's broker has its
   own login store, holding only its own logins. The org rule grants any
   login its slug, whichever environment the login was made for, and the same
   slug can belong to different orgs in preview and prod. With a shared
   store, a preview org's login would open that slug on prod.

   The store is the environment's database (rule 9), so a copy of another
   environment's database brings that environment's logins with it. They are
   removed from the copy before this environment's broker reads it.

9. **Device logins are managed in the app.** The org's login is in the org
   settings, and a device's own login is in that device's settings. The backend
   creates and deletes them, so it is what enforces rules 5 and 6. A
   sidecar next to the broker copies them, with their topic rules, from the
   app's database into the broker's own password and ACL files, and reloads the
   broker when they change. A reload disconnects only the devices whose login was
   deleted or got a new password. The broker never waits for the database: if it
   is down, the last copy stays in use. The sidecar also refuses a rule outside
   the login's slug, except one for a single device on the older base (rule 4).

   The copy lags by seconds, and by longer if the sidecar cannot reach the
   database. So the confirmation in rule 6 has to come from the sidecar. A fixed
   wait is not one.

   The sidecar reads the logins through one function, one row per topic rule:

   ```sql
   trakrf.mqtt_broker_logins()
     returns table (username text, password_hash text, access text, topic text)
   ```

   `access` is `read`, `write` or `readwrite`. A login without a topic rule never
   reaches the broker. The function is `SECURITY DEFINER` with a fixed
   `search_path`. Because it returns hashes, the migration that creates it also
   revokes `EXECUTE` from `PUBLIC`, and grants it to the sidecar's database role,
   `trakrf-broker`, where that role exists. That role can read no table.

10. **A password is shown once and stored only as a hash.** The hash is
    Mosquitto's own PBKDF2-SHA512 format with 101 rounds,
    `$7$101$<salt>$<hash>`, not the plain SHA-256 used for API key secrets. The
    salt is 12 bytes and the hash 64, both in base64; the sidecar refuses any
    other length. More rounds would pause the broker, which checks
    every connected device again on each reload. So few are safe only because
    the password is long and generated, so nobody may choose their own. Nobody
    can read a password back, including us, so a device added later gets its
    own `<slug>.<name>` login unless the org kept its password. An org that
    loses its password gets a new login by overlap (rule 7). A device with its
    own login gets a new password without affecting any other device.
    Where a provisioning script sets up the device, the script creates that
    device's login and writes the password in the same step, so nobody has to
    copy it.

## Alternatives

- **Requiring a login per device from the start.** Nothing here prevents
  per-device logins, and they limit a leaked password to one device. Making
  them the minimum means a login to create, deliver and revoke for every device
  before any org is isolated.
- **Client certificates** (TRA-1137). Stronger than a password, and the same
  rules can key on the certificate's name. GL-S10 gateways make it impractical
  as the only method.
- **A broker per org.** The strongest isolation, at an operating cost we
  cannot carry.

- **An auth plugin that queries the database** (mosquitto-go-auth). Mosquitto
  waits for each answer, and the plugin puts no time limit on a query. In a
  test with the database cut off silently, as when its node dies, one unknown
  device signing in froze the broker for every org.
- **Mosquitto's dynamic security plugin.** It keeps its own list of logins, so
  the backend would have to push every change to it and keep the two in step.

## Consequences

- **Devices sharing an org's login are not protected from each other.** A
  password taken from one can read that org's traffic and command its other
  readers and alarm outputs. This is accepted; a narrower login is the remedy where it is
  not. Replacing that password means updating every device that uses it.
- **A denied client looks healthy.** Mosquitto accepts the connection and the
  QoS 0 publish, then drops the message. A check that a login works must see a
  real message arrive, as `Daemon.RotateCredential` does
  (`mqtt-rpc/CREDENTIALS.md`).
- **The order is fixed.** Isolation holds only after the last step:
  1. The backend gets its own login, and each environment its own login store.
  2. RPC replies move under the device's base, and the backend checks where a
     reply came from. A reader moved to an org login before this has its replies
     dropped without an error, so it looks offline to every call that waits for
     one, including a password change.
  3. Devices move to org logins.
  4. Any login shared between orgs is deleted.
- The rules were run on Mosquitto 2.0.21, the deployed version, in a throwaway
  broker: a login could not publish to or read another org's topics, including
  through `#` and `+` and between slugs where one is a prefix of the other.
- The broker's configuration and the service logins live in trakrf/infra. Device
  logins live in the app's database, and that is the source of truth. The
  broker's files are a copy. If the broker's pod is replaced while the database
  is down, only the service logins work until it is back. This ADR is the
  contract both implement.
