# shellcheck shell=bash
# shellcheck disable=SC2016,SC2153,SC2154  # jq filters are single-quoted on purpose; settings and reader globals come from lib.sh
# The platform half of commissioning, over the HTTP API: no database access and
# no cluster access, so it works against any environment the settings name.
# Sourced by commission.sh.

# papi METHOD PATH [JSON]: one API call. The body lands in PAPI. Anything but a
# 2xx stops the script, which is why this is never called inside $(...): there
# the stop would end only the subshell, and the step would carry on with nothing.
# The token goes to curl in a config file descriptor, not on its command line.
papi() {
  local out code
  out=$(curl -sS -m 30 -X "$1" "$API_URL$2" --config <(printf 'header = "Authorization: Bearer %s"\n' "$TOK") \
    -H 'Content-Type: application/json' ${3:+--data "$3"} -w '\n%{http_code}') || die "no answer from $API_URL"
  code=${out##*$'\n'}; PAPI=${out%$'\n'*}
  case $code in 2*) ;; *) die "$1 $2 -> HTTP $code: $(printf '%s' "$PAPI" | head -c 300)" ;; esac
}
pj() { jq -r "$@" <<<"$PAPI"; }   # pj FILTER: read the last reply

platform_login() {   # -> TOK. The login's current org must be the one ORG_SLUG names.
  local cur
  need API_URL ORG_SLUG; need_secret API_EMAIL API_PASSWORD
  TOK=$(E=$(secret_get API_EMAIL) P=$(secret_get API_PASSWORD) jq -n '{email: env.E, password: env.P}' |
    curl -sS -m 30 "$API_URL/api/v1/auth/login" -H 'Content-Type: application/json' --data @- | jq -r '.data.access_token // empty' 2>/dev/null)
  [ -n "$TOK" ] || die "login to $API_URL as API_EMAIL failed"
  # Not switched from here: a switch outlives this run and moves the login for whoever shares it.
  papi GET /api/v1/users/me; cur=$(pj '.data.current_org.identifier // empty')
  [ "$cur" = "$ORG_SLUG" ] || die "this login's current org is '$cur', not '$ORG_SLUG': switch org in the app, or fix ORG_SLUG"
}

# shortcut: one page of 200, the API's maximum. An org with more readers than that needs paging here.
find_device() { papi GET '/api/v1/scan-devices?limit=200'; dev=$(pj --arg t "$1" '[.data[] | select(.publish_topic == $t) | .id][0] // empty'); }   # -> dev

# register <reader> <place> [location-key] [location-name]
# The topic names the place, not the box: a replacement reader takes it over
# with nothing re-registered. Safe to re-run: it finds before it creates.
step_register() {
  local place=${1:?usage: register <reader> <place> [location-key] [location-name]} lkey=${2:-} lname=${3:-${2:-}}
  local topic dev sp ant loc='' body
  topic=$ORG_SLUG/$place; ant=$(model_antenna "$MODEL")
  platform_login
  find_device "$topic"
  if [ -z "$dev" ]; then
    # Both models register as csl_cs463 until the platform has a CS203X device type.
    body=$(jq -n --arg n "$MODEL-$place" --arg t "$topic" --arg m "${MODEL^^}" \
      --arg d "MAC $MAC, host csl-7b$MAC6, client id $READER" \
      '{name: $n, type: "csl_cs463", transport: "mqtt", publish_topic: $t, model: $m, description: $d, is_active: true}')
    papi POST /api/v1/scan-devices "$body"; dev=$(pj '.data.id // empty')
    [ -n "$dev" ] || die "the platform created a scan device but returned no id"
    echo "scan device $dev created on $topic"
  else echo "scan device $dev already on $topic"; fi
  if [ -n "$lkey" ]; then
    papi GET "/api/v1/locations?external_key=$(jq -rn --arg k "$lkey" '$k | @uri')"; loc=$(pj '.data[0].id // empty')
    if [ -z "$loc" ]; then
      papi POST /api/v1/locations "$(jq -n --arg k "$lkey" --arg n "$lname" '{external_key: $k, name: $n, is_active: true}')"
      loc=$(pj '.data.id // empty'); [ -n "$loc" ] || die "the platform created a location but returned no id"
      echo "location $loc ($lkey) created"
    else echo "location $loc ($lkey) exists"; fi
  fi
  # Creating the device made one scan point, "Antenna 1" on port 1. Point it at
  # the antenna this model reads on, and at the location when there is one.
  papi GET "/api/v1/scan-devices/$dev/scan-points"; sp=$(pj '.data[0].id // empty')
  [ -n "$sp" ] || die "scan device $dev has no scan point"
  body=$(jq -n --argjson a "$ant" --arg l "$loc" '{name: "Antenna \($a)", antenna_port: $a} + (if $l == "" then {} else {location_id: ($l | tonumber)} end)')
  papi PATCH "/api/v1/scan-points/$sp" "$body"; pj -c '.data | {scan_point: .id, name, antenna_port, location_id}'
  [ -n "$loc" ] || echo "NOTE: no location given. The scan point still produces raw scans, but nothing downstream can say where a read happened."
}

# output <reader> <place> <gpo-port> <name>: an alarm output on one of the reader's own GPO ports
step_output() {
  local place=${1:?usage: output <reader> <place> <gpo-port> <name>} port=${2:?gpo port} name=${3:?name} dev loc body
  platform_login
  find_device "$ORG_SLUG/$place"
  [ -n "$dev" ] || die "no scan device on $ORG_SLUG/$place: run register first"
  papi GET '/api/v1/output-devices?limit=200'
  if pj -e --arg n "$name" --argjson d "$dev" --argjson p "$port" \
      '.data[] | select(.scan_device_id == $d and (.name == $n or .switch_id == $p))' > /dev/null; then
    echo "an output device named '$name' or on GPO $port already exists on scan device $dev"; return
  fi
  papi GET "/api/v1/scan-devices/$dev/scan-points"; loc=$(pj '.data[0].location_id // empty')
  body=$(jq -n --arg n "$name" --argjson p "$port" --argjson d "$dev" --arg l "$loc" --argjson m "$OUTPUT_METADATA" \
    '{name: $n, type: "csl_gpo", transport: "mqtt", switch_id: $p, scan_device_id: $d, metadata: $m, is_active: true}
     + (if $l == "" then {} else {location_id: ($l | tonumber)} end)')
  papi POST /api/v1/output-devices "$body"; pj -c '.data | {id, name, switch_id, location_id, scan_device_id, metadata}'
}

platform_reads() {   # are this reader's reads reaching the platform? The live stream, for 15 s. Exit 1 when it shows none
  local n
  platform_login
  # The stream is read to its timeout and counted afterwards: cutting the pipe at
  # the first match fails the pipeline, and the opening snapshot proves nothing.
  n=$(curl -sN -m 15 --config <(printf 'header = "Authorization: Bearer %s"\n' "$TOK") "$API_URL/api/v1/reads/stream?reader=$1" 2>/dev/null | grep -c '^event: upsert')
  if [ "${n:-0}" -gt 0 ]; then echo "platform: $n tag updates from $1 in 15 s"
  else echo "platform: NO reads from $1 seen in 15 s"; return 1; fi
}
