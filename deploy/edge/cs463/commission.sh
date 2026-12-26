#!/usr/bin/env bash
# Commission a CSL fixed reader (CS463 or CS203X), one step per run:
#   commission.sh <step> <reader> [args]
# <reader> is the reader key: cs463-xxyyzz or cs203x-xxyyzz, the model plus the
# last three MAC octets. Settings come from commission.env, secrets from the
# file it names; a secret travels on stdin or through `curl --config -`, never
# in argv or output. The order of steps and what each proves is in README.md
# and docs/runbooks/commissioning-a-cs463.md.
set -uo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/../../.." && pwd)
# shellcheck source=deploy/edge/cs463/lib.sh
. "$HERE/lib.sh"
# shellcheck source=deploy/edge/cs463/platform.sh
. "$HERE/platform.sh"
# shellcheck source=deploy/edge/cs463/testbed.sh
. "$HERE/testbed.sh"

STEPS="first baseline access address_dhcp dhcp_reserve address_static link setup register output
cloudserver heartbeat seed install recover release recover_login ready ctl health rpc gpo_pulse poweroff api factory_restore"
usage() { echo "usage: commission.sh <step> <reader> [args]"; echo "steps: $STEPS" | fmt -w 78; exit 2; }
[ $# -ge 2 ] || usage
STEP=$1; shift
case " $(echo "$STEPS" | tr '\n' ' ') " in *" $STEP "*) ;; *) usage ;; esac
reader_parse "$1"; shift
load_settings

# ServerAlive: a session to an address the reader has just left ends in seconds instead of hanging.
rssh() { ssh -o BatchMode=yes -o ConnectTimeout=10 -o ServerAliveInterval=3 -o ServerAliveCountMax=3 "$READER" "$@"; }
reader_ip() { ssh -G "$READER" 2>/dev/null | awk '$1 == "hostname" {print $2}'; }
say() { echo "== $(date -u +%T) $*"; }

# The vendor /API. One definition, used from here (B = the reader's address)
# and prepended to the scripts that must run on the reader (B = localhost)
# because they change the address they would be talking to.
# shellcheck disable=SC2016
API_FNS='
ack() { grep -oE "<Ack>[^<]*|<Error[^>]*>"; }
api_try() { printf "url = \"%s?command=%s&username=%s&password=%s\"\n" "$B" "$1" "$2" "$3" | curl -s -m 20 --config -; }
api_login() {   # api_login USER PASSWORD -> S. One session per user: a leftover one is forced out.
  S=$(api_try login "$1" "$2" | grep -oE "session_id=[^<]+" | cut -d= -f2)
  if [ -z "$S" ]; then api_try forceLogout "$1" "$2" >/dev/null
    S=$(api_try login "$1" "$2" | grep -oE "session_id=[^<]+" | cut -d= -f2); fi
  [ -n "$S" ]
}
cq() { printf "%s" "$1" | sed "s/[\\\\\"]/\\\\&/g"; }   # a value, escaped for a curl config line
# api COMMAND [curl args]: the session id, and SECRET when set (one name=value),
# reach curl in a config on stdin, so neither is on a command line.
api() { c=$1; shift
  { printf "data-urlencode = \"session_id=%s\"\n" "$S"
    [ -z "${SECRET:-}" ] || printf "data-urlencode = \"%s\"\n" "$(cq "$SECRET")"; } |
    curl -s -m 30 -G "$B" --config - --data-urlencode "command=$c" "$@"; }
'
eval "$API_FNS"
api_open() {   # log in as root from here, with the reader's web password
  need_secret "${KEYU}_WEB_PASS"
  B=http://$(reader_ip)/API
  api_login root "$(secret_get "${KEYU}_WEB_PASS")" || die "cannot log in to $B as root"
}
api_close() { api logout >/dev/null; }

# remote NAMES <<'EOF' ...script... EOF: run a script on the reader. NAMES are
# shell variables here whose values go ahead of the script on stdin and arrive
# as the same variables there.
remote() {
  local n reads=''
  for n in $1; do reads+="read -r $n; export $n; "; done
  { for n in $1; do printf '%s\n' "${!n}"; done; printf '%s\nB=http://localhost/API\n' "$API_FNS"; cat; } |
    rssh "sh -c '$reads exec sh -s'"
}

factory_backup() {   # the vendor app's config and certs, once per reader; an existing copy is never replaced
  local backup=$BACKUP_DIR/$READER-factory.tgz
  mkdir -p "$BACKUP_DIR"
  if [ -s "$backup" ]; then echo "backup: kept the existing $backup"; return; fi
  # Written beside its final name and moved, so a transfer cut short is never taken for the backup.
  if ! { rssh 'tar -C /opt/EmbeddedGlassFish -czf - config cert' > "$backup.part" && tar -tzf "$backup.part" > /dev/null; }; then
    rm -f "$backup.part"; die "backup failed"
  fi
  mv "$backup.part" "$backup"
  echo "backup: $backup, $(tar -tzf "$backup" | wc -l) entries"
}

# verify_reader ADDRESS: stop unless the reader answering there is the one the
# key names, by model and by MAC. Nothing is changed. Leaves B, a root session
# S (the caller closes it), and PW, the root password that worked.
verify_reader() {
  local addr=$1 st model mac
  PW=$(secret_get "${KEYU}_WEB_PASS"); PW=${PW:-csl}
  B=http://$addr/API
  st=$(api_try getReaderStatus root "$PW")
  [ -n "$st" ] || die "no answer from $B: wrong address or cable, or the vendor app is wedged (reboot the reader)"
  # A reader put back to factory state has its factory password again, whatever the secrets file holds.
  grep -q '<Model ' <<<"$st" || { PW=csl; st=$(api_try getReaderStatus root csl); }
  model=$(grep -oE '<Model name="[^"]*"' <<<"$st" | cut -d'"' -f2)
  echo "model: ${model:-not reported}"
  grep -oE '(reader_serial_number|rfid_firmware|web_application)="[^"]*"' <<<"$st" | tr '\n' ' '; echo
  case "${model,,}" in "$MODEL"*) ;; *) die "the reader at $addr says its model is '${model:-nothing}', but the key says $MODEL" ;; esac
  api_login root "$PW" || die "cannot log in at $B"
  NET=$(api getNetworkConfig)
  mac=$(grep -ioE '00:05:7b(:[0-9a-f]{2}){3}' <<<"$NET" | head -1)
  [ "${mac^^}" = "$MAC" ] || { api_close; die "the reader at $addr has MAC '${mac:-not reported}', but the key says $MAC: wrong reader on this address"; }
}

step_baseline() {   # what is on the wire, before anything changes
  local addr=${ADDR:-$FACTORY_IP}
  verify_reader "$addr"
  # shellcheck disable=SC2001  # the replacement is a newline
  sed 's/></>\n</g' <<<"$NET" | grep -i 'type="ethernet"' | grep -oE '(MAC|dhcpmode|ip|gateway)="[^"]*"' | tr '\n' ' '; echo
  api getDateTime | grep -oE '<UTCDateTime>[^<]*'; date -u '+here UTC:    %Y-%m-%d %H:%M:%S'
  echo "users: $(api listUsers | grep -oE 'username="[^"]*"' | tr '\n' ' ')"
  api_close
  echo "baseline ok: $READER at $addr"
}

step_access() {   # passwords, SSH key and alias; then prove the factory password is dead
  local pub=${SSH_PUBKEY:-$HOME/.ssh/id_ed25519.pub} w sp host addr csl new
  [ -r "$pub" ] || die "no SSH public key at $pub (ssh-keygen -t ed25519)"
  # Which reader is this? Checked before the key goes on or anything is stored against the alias.
  addr=$(reader_ip)
  if [ -z "$addr" ] || [ "$addr" = "$READER" ]; then addr=${ADDR:-$FACTORY_IP}; fi   # no alias yet: it is where a new reader is
  verify_reader "$addr" > /dev/null; api_close
  secret_put "${KEYU}_WEB_PASS" "$(gen_pass)"; secret_put "${KEYU}_SSH_PASS" "$(gen_pass)"
  secret_put "${KEYU}_TRAKRF_PASS" "$(gen_pass)"
  need_secret "${KEYU}_WEB_PASS" "${KEYU}_SSH_PASS" "${KEYU}_TRAKRF_PASS"
  w=$(secret_get "${KEYU}_WEB_PASS"); sp=$(secret_get "${KEYU}_SSH_PASS")
  grep -q "^Host $READER\$" "${SSH_CONFIG:-$HOME/.ssh/config}" 2>/dev/null || alias_set "$READER" "$addr"
  if ! rssh true 2>/dev/null; then
    SSHPASS=csl sshpass -e ssh -o StrictHostKeyChecking=accept-new -o PubkeyAuthentication=no \
      -o PreferredAuthentications=password "$READER" \
      'mkdir -p /home/root/.ssh && chmod 700 /home/root/.ssh && cat >> /home/root/.ssh/authorized_keys && chmod 600 /home/root/.ssh/authorized_keys && echo key installed' < "$pub" | tail -1
  fi
  host=$(rssh hostname) || die "SSH with the key failed"
  [ "$host" = "csl-7b$MAC6" ] || die "SSH reaches $host, not csl-7b$MAC6. This machine's key is on that reader; its passwords were not changed"
  factory_backup   # before the first change, so it holds the factory passwords too
  printf 'root:%s\n' "$sp" | rssh 'chpasswd && echo "ssh password set"' || die "could not set the SSH password"
  NW=$w remote NW <<'EOF' || die "the web password is not as it should be: see the lines above"
if api_login root csl; then SECRET="password=$NW"; echo "web password: $(api setUserPassword --data-urlencode username=root | ack)"; SECRET=; api logout >/dev/null
else echo "web password: factory login refused (already changed)"; fi
bad=0
r=$(api_try login root csl | grep -oE 'msg="[^"]*"|OK: session_id'); echo "API  csl: $r"; case $r in OK*) bad=1 ;; esac
if api_login root "$NW"; then echo "API  new: OK"; api logout >/dev/null; else echo "API  new: FAILED"; bad=1; fi
echo "Form csl: $(curl -s -o /dev/null -w '%{http_code} %{redirect_url}' --data 'username=root&password=csl' http://localhost/Login)"
J=$(mktemp); echo "Form new: $(printf 'data-urlencode = "password=%s"\n' "$NW" | curl -s -o /dev/null -c "$J" -w '%{http_code} %{redirect_url}' --config - --data-urlencode username=root http://localhost/Login)"
curl -s -o /dev/null -b "$J" http://localhost/Logout; rm -f "$J"
exit $bad
EOF
  csl=$(SSHPASS=csl timeout 20 sshpass -e ssh -o PubkeyAuthentication=no -o PreferredAuthentications=password -o NumberOfPasswordPrompts=1 "$READER" true 2>&1 | grep -o 'Permission denied' | head -1)
  new=$(SSHPASS=$sp timeout 20 sshpass -e ssh -o PubkeyAuthentication=no -o PreferredAuthentications=password -o NumberOfPasswordPrompts=1 "$READER" 'echo shell ok' 2>&1 | tail -1)
  echo "SSH  csl: $csl"; echo "SSH  new: $new"
  if [ "$csl" != "Permission denied" ] || [ "$new" != "shell ok" ]; then die "the SSH password is not as it should be: see the two lines above"; fi
}

# Send one setNetworkConfig from the reader itself, detached: the request must
# not depend on the address it is about to drop.
net_switch() {   # net_switch "dhcpmode=…&…" [root web password; default: the stored one]
  [ -n "${2:-}" ] || need_secret "${KEYU}_WEB_PASS"
  NW=${2:-$(secret_get "${KEYU}_WEB_PASS")} Q=$1 remote 'NW Q' <<'EOF'
api_login root "$NW" || { echo "reader login failed"; exit 1; }
nohup sh -c "curl -s \"$B?session_id=$S&command=setNetworkConfig&type=ethernet&$Q\" > /tmp/net-switch.out 2>&1; sleep 3; curl -s \"$B?session_id=$S&command=logout\" >/dev/null" </dev/null >/dev/null 2>&1 &
echo "address change dispatched $(date -u +%T)"
EOF
}
net_confirm() {   # the reader answers on its new address, and says what it now uses
  local ip=$1 i=0 was
  was=$(reader_ip)
  alias_set "$READER" "$ip"
  until rssh true 2>/dev/null; do
    i=$((i + 1))
    if [ $i -ge 24 ]; then   # it never arrived: put the alias back, so the next step still finds the reader
      alias_set "$READER" "$was"
      die "$READER did not answer SSH at $ip in 24 tries. The alias is back on $was; if the reader refused the change it is still there"
    fi
    sleep 5
  done
  SVC=$SVC BH=${BROKER_HOST:-} remote 'SVC BH' <<'EOF' || die "the reader did not acknowledge the address change"
a=$(grep -oE '<Ack>[^<]*|<Error[^>]*>' /tmp/net-switch.out); echo "ack: $a"
connmanctl services "$SVC" | grep -E 'IPv4 =|Nameservers ='
[ -z "$BH" ] || echo "broker $BH resolves: $(nslookup "$BH" 2>&1 | tail -1)"
case $a in "<Ack>OK"*) ;; *) exit 1 ;; esac
EOF
}

step_address_dhcp() {   # the first network step: off the factory address, onto a bench lease
  local ip i=0 out
  out=$(net_switch 'dhcpmode=1') || die "address change not sent: $out"
  echo "$out" | tail -1
  until ip=$(lease_ip "$MAC"); do
    i=$((i + 1)); [ $i -ge 18 ] && die "no DHCP lease for $MAC after 90 s (\$DHCP_LEASES_CMD shows none); the SSH alias is unchanged"
    sleep 5
  done
  echo "lease: $ip"
  net_confirm "$ip"
}

step_dhcp_reserve() {   # dhcp_reserve <reader> <ip>: pin the bench address. Reloading drops the bench LAN for a moment
  local ip=${1:?usage: dhcp_reserve <reader> <ip>}
  # A bad line in that file stops the bench DHCP server for every reader.
  [[ $ip =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]] || die "'$ip' is not an IPv4 address; nothing was written"
  if grep -qi "$MAC" "$DHCP_HOSTS_FILE" 2>/dev/null; then echo "reservation exists: $(grep -i "$MAC" "$DHCP_HOSTS_FILE")"; return; fi
  echo "dhcp-host=$MAC,$ip,$READER" | sudo tee -a "$DHCP_HOSTS_FILE" && eval "$DHCP_RELOAD"
}

step_address_static() {   # address_static <reader> <ip>: the address it ships on, with the site's DNS in the same call
  local ip=${1:?usage: address_static <reader> <ip>} out
  need NET_MASK NET_GATEWAY NET_DNS1 NET_DNS2
  out=$(net_switch "dhcpmode=0&ip=$ip&mask=$NET_MASK&gateway=$NET_GATEWAY&dns_server1=$NET_DNS1&dns_server2=$NET_DNS2") || die "address change not sent: $out"
  echo "$out" | tail -1
  net_confirm "$ip"
}

step_first() {   # everything a reader needs the factory address for; then the next one can be plugged in
  if ! { step_baseline && step_access && step_address_dhcp; }; then die "stopped; the factory address is still in use"; fi
  say "$READER is on its own address. The factory address is free: plug in the next reader."
}

step_link() {   # gigabit PHY: anything but 1000/full, or a drop after the last link-up, is a cable or port fault
  # shellcheck disable=SC2016
  rssh 'sp=$(cat /sys/class/net/eth0/speed); dx=$(cat /sys/class/net/eth0/duplex); k=$(journalctl -b -k --no-pager | grep -E "Link is (Up|Down)")
n=$(echo "$k" | grep -c "Link is Down"); echo "$k" | sed -E "s/^(.{15}).*Link is (Up|Down)( - ([0-9]+[MG]bps))?.*/\1 \2 \4/" | tail -4 | tr "\n" ";"; echo
if [ "$sp" = 1000 ] && [ "$dx" = full ] && echo "$k" | tail -1 | grep -q "Link is Up"; then echo "LINK OK: $sp Mbps $dx (downs this boot: $n)"
else echo "LINK FAIL: $sp Mbps $dx, downs this boot: $n -- swap the cable before anything else"; exit 1; fi'
}

step_setup() {   # reader id, UTC, factory backup, nothing left that publishes, the accounts
  local lists c cmd idp id users pf off r bad=0
  need_secret "${KEYU}_WEB_PASS" "${KEYU}_TRAKRF_PASS"
  [ -z "${OPERATOR_USER:-}" ] || need_secret OPERATOR_PASS
  factory_backup
  api_open
  echo "setReaderID: $(api setReaderID --data-urlencode "reader_id=$READER" --data-urlencode desc= | ack)"
  echo "setTimeZone: $(api setTimeZone --data-urlencode time_zone=00:00 --data-urlencode dst=0 | ack)"
  lists=$(mktemp -d)
  for c in listServer listResultantAction listEvent listHeartBeat listPowerUpNotification listReaderErrorNotification listGPIInterruptNotification; do
    api "$c" > "$lists/$c.xml"
  done
  python3 "$HERE/factory_cleanup.py" "$lists" "$SERVER_ID" "$EVENT_ID" > "$lists/plan" || { api_close; rm -rf "$lists"; die "could not plan the cleanup"; }
  while IFS=$'\t' read -r cmd idp id; do
    off=(); [ "$cmd" = enableEvent ] && off=(--data-urlencode enable=false)   # an armed factory event is disabled, not deleted
    r=$(api "$cmd" --data-urlencode "$idp=$id" "${off[@]}" | ack); echo "  $cmd${off:+ off} [$id]: $r"
    case $r in "<Ack>OK"*) ;; *) bad=1 ;; esac
  done < "$lists/plan"
  rm -rf "$lists"
  r=$(api listServer | grep -oE 'server_id="[^"]*"' | grep -vxF "server_id=\"$SERVER_ID\"" | tr '\n' ' ')
  echo "servers left besides ours: ${r:-none}"; [ -z "$r" ] || bad=1
  users=$(api listUsers | grep -oE 'username="[^"]*"')
  pf=$(umask 077; mktemp)
  add_user() {   # add_user NAME SECRET DESC RIGHTS
    local a=() kv
    if grep -qx "username=\"$1\"" <<<"$users"; then echo "user $1: exists"; return; fi
    for kv in $4; do a+=(--data-urlencode "$kv"); done
    secret_get "$2" | tr -d '\n' > "$pf"
    r=$(api addUser --data-urlencode "username=$1" --data-urlencode "password@$pf" --data-urlencode "desc=$3" "${a[@]}" | ack)
    echo "addUser $1: $r"; case $r in "<Ack>OK"*) ;; *) bad=1 ;; esac
  }
  add_user trakrf "${KEYU}_TRAKRF_PASS" 'TrakRF mqtt-rpcd daemon' "$DAEMON_RIGHTS"
  [ -z "${OPERATOR_USER:-}" ] || add_user "$OPERATOR_USER" OPERATOR_PASS "$OPERATOR_DESC" "$OPERATOR_RIGHTS"
  rm -f "$pf"
  grep -qx 'username="ExampleUser1PWDcsl"' <<<"$users" &&
    echo "delUser ExampleUser1PWDcsl: $(api delUser --data-urlencode username=ExampleUser1PWDcsl | ack)"
  echo "users now: $(api listUsers | grep -oE 'username="[^"]*"' | tr '\n' ' ')"
  api_close
  echo "cert dir entries: $(rssh 'ls -A /opt/EmbeddedGlassFish/cert/CloudServer/ 2>/dev/null | wc -l')"
  [ $bad = 0 ] || die "setup did not finish cleanly: a line above shows an error, or a server that is still there"
}

step_cloudserver() {   # cloudserver <reader> <place>: the one golden entity the daemon does not create
  local topic=$ORG_SLUG/${1:?usage: cloudserver <reader> <place>} cf r args=() bad=0 here there
  need ORG_SLUG BROKER_HOST; need_secret BROKER_USER BROKER_PASS
  if [ "$BROKER_TLS" = true ]; then need BROKER_CA; [ -r "$BROKER_CA" ] || die "cannot read BROKER_CA=$BROKER_CA"
    args=(--data-urlencode ssl_version=TLSv1.2 --data-urlencode two_way_authentication=false); fi
  api_open
  cf=$(umask 077; mktemp)
  printf 'data-urlencode = "username=%s"\ndata-urlencode = "password=%s"\n' \
    "$(cq "$(secret_get BROKER_USER)")" "$(cq "$(secret_get BROKER_PASS)")" > "$cf"
  r=$(api setServerID --config "$cf" --data-urlencode "server_id=$SERVER_ID" --data-urlencode 'desc=Managed by TrakRF mqtt-rpc daemon' \
    --data-urlencode type=MQTT --data-urlencode "server_ip=$BROKER_HOST" --data-urlencode "server_port=$BROKER_PORT" \
    --data-urlencode "client_id=$READER" --data-urlencode "enable_ssl=$BROKER_TLS" "${args[@]}" \
    --data-urlencode "topic=$topic" --data-urlencode clean_session=true --data-urlencode qos=0)
  rm -f "$cf"; r=$(ack <<<"$r"); echo "setServerID: $r"
  case $r in "<Ack>OK"*) ;; *) bad=1 ;; esac
  if [ "$BROKER_TLS" = true ]; then
    # The PEM is the POST body and the parameters the query string; curl -G would move the body too.
    r=$(printf 'url = "%s?session_id=%s&command=setServerCertificate&server_id=%s&serverCertFile=trust-anchors.pem"\n' "$B" "$S" "${SERVER_ID// /%20}" |
      curl -s -m 30 -X POST --data-binary @"$BROKER_CA" -H 'Content-Type: application/octet-stream' --config - | ack)
    echo "setServerCertificate: $r"; case $r in "<Ack>OK"*) ;; *) bad=1 ;; esac
  fi
  api listServer | sed 's/></>\n</g' | grep '^<Server' |
    grep -oE '(clean_session|client_id|qos|server_certificate|server_id|server_ip|server_port|topic|enable_ssl)="[^"]*"' | tr '\n' ' '; echo
  api_close
  if [ "$BROKER_TLS" = true ]; then
    here=$(sha256sum < "$BROKER_CA" | cut -c1-16)
    there=$(rssh "sha256sum < '/opt/EmbeddedGlassFish/cert/CloudServer/$SERVER_ID/trust-anchors.pem'" | cut -c1-16)
    echo "trust bundle here:      $here"; echo "trust bundle on reader: $there"
    [ "$here" = "$there" ] || bad=1
  fi
  # The pattern reaches grep on stdin, so the password is on no command line on the reader either.
  # shellcheck disable=SC2016
  secret_get BROKER_PASS | rssh 'read -r P; if printf "\"%s\"" "$P" | grep -qFf - /opt/EmbeddedGlassFish/config/CloudServer
then echo "credential on reader: matches"; else echo "credential on reader: MISMATCH"; exit 1; fi' || bad=1
  [ $bad = 0 ] || die "the CloudServer is not as it should be: see the lines above. Do not go on to seed"
  echo "next: seed (it reboots the reader, which a new CloudServer needs)"
}

step_heartbeat() {   # the vendor app's own MQTT heartbeat, through the client that carries the reads
  # Its own data format: under the reads format a heartbeat is published as a read with one empty tag.
  local r verb bad=0 fields=() i=0 f
  for f in RFIDReaderName:rfidReaderName RFIDReaderInternalSerialNumber:rfidReaderInternalSerialNumber \
    RFIDReaderSerialNumber:rfidReaderSerialNumber HeartBeatFlag:heartBeatFlag TimeOfHeartBeat:timeOfHeartBeat \
    TimeStampOfHeartBeat:timeStampOfHeartBeat TimeZone:timeZone; do
    i=$((i + 1)); fields+=(--data-urlencode "field$i=${f%%:*}" --data-urlencode "label$i=${f#*:}")
  done
  api_open
  verb=add; api listDataFormat | grep -qF "data_format_id=\"$HEARTBEAT_FORMAT_ID\"" && verb=mod
  r=$(api ${verb}DataFormat --data-urlencode "data_format_id=$HEARTBEAT_FORMAT_ID" --data-urlencode 'desc=Managed by TrakRF' \
    --data-urlencode format=JSON "${fields[@]}" | ack); echo "${verb}DataFormat: $r"
  case $r in "<Ack>OK"*) ;; *) bad=1 ;; esac
  verb=add; api listHeartBeat | grep -qF "heart_beat_id=\"$HEARTBEAT_ID\"" && verb=mod
  # enableReset does nothing for the MQTT type: only the arping heartbeat resets the network.
  r=$(api ${verb}HeartBeat --data-urlencode "heart_beat_id=$HEARTBEAT_ID" --data-urlencode type=MQTT \
    --data-urlencode "interval=$HEARTBEAT_INTERVAL" --data-urlencode address= --data-urlencode "server_id=$SERVER_ID" \
    --data-urlencode "data_format_id=$HEARTBEAT_FORMAT_ID" --data-urlencode enableReset=false \
    --data-urlencode resetPort=ethernet --data-urlencode tryBeforeReset=5 --data-urlencode enable=true | ack)
  echo "${verb}HeartBeat: $r"; case $r in "<Ack>OK"*) ;; *) bad=1 ;; esac
  api listHeartBeat | sed 's/></>\n</g' | grep -F "heart_beat_id=\"$HEARTBEAT_ID\"" |
    grep -oE '(data_format_id|enable|interval|server_id|type)="[^"]*"' | tr '\n' ' '; echo
  api_close
  [ $bad = 0 ] || die "the heartbeat is not set: see the lines above (it needs the CloudServer from cloudserver)"
}

wait_api() {   # a healthy /API answers a bogus command with an error; a wedged one answers nothing
  local i r
  sleep 30   # the app that is shutting down can still answer for a few seconds
  for i in $(seq 1 37); do
    sleep 10
    r=$(rssh 'curl -s --max-time 8 "http://localhost/API?command=bogus" | grep -c "<Error"; cut -d. -f1 /proc/uptime' 2>/dev/null | tr '\n' ' ')
    # shellcheck disable=SC2086
    set -- $r
    [ "${1:-0}" = 1 ] && { echo "$(date -u +%T) /API answering (uptime ${2}s)"; return 0; }
  done
  echo "/API not answering after 400 s: the vendor app is wedged. Go on to install; the daemon clears a wedge"
}

step_seed() {   # the daemon's env file, then the clean reboot a new CloudServer needs
  local t extra=''
  t=$(secret_get "${KEYU}_TRAKRF_PASS"); [ -n "$t" ] || die "no ${KEYU}_TRAKRF_PASS"
  [ "$MODEL" = cs463 ] || extra="READERD_MODEL=$MODEL"
  printf 'READER_API_USER=trakrf\nREADER_API_PASS=%s\n%s\n' "$t" "$extra" |
    rssh 'umask 077; mkdir -p /opt/trakrf && grep -v "^$" > /opt/trakrf/mqtt-rpcd.env || exit 1; sed "s/PASS=.*/PASS=…/" /opt/trakrf/mqtt-rpcd.env | tr "\n" " "; echo' ||
    die "could not write the daemon's settings; the reader was not rebooted"
  rssh 'sync; (sleep 1; systemctl reboot) >/dev/null 2>&1 &'; echo "reboot sent $(date -u +%T)"
  wait_api
}

step_install() {   # the daemon, its rollback guard and the recover login, built from this checkout
  (cd "$REPO" && echo "build $(git describe --tags --match 'v[0-9]*' 2>/dev/null || echo dev)" && sh deploy/edge/mqtt-rpc/install.sh "$READER") 2>&1 | tail -5
}

step_recover() {   # the one credential a site's IT is given; it opens no shell
  secret_put "${KEYU}_RECOVER_PASS" "$(gen_pass 20)"
  secret_get "${KEYU}_RECOVER_PASS" | sh "$REPO/deploy/edge/mqtt-rpc/set-recover-password.sh" "$READER" ||
    die "could not set the recover password on the reader; the one in the secrets file is not on it"
  rssh 'passwd -S recover | cut -d" " -f1,2'
}

step_release() {   # release <reader> <place>: onto the newest signed release, over the broker: proves remote update
  local place=${1:?usage: release <reader> <place>} tag sha
  if [ "$MODEL" != cs463 ]; then
    # A release cut before READERD_MODEL existed runs this reader as a CS463: it
    # would arm an antenna the reader does not have if it ever recreated the profile.
    tag=$(curl -fsS -m 20 "https://api.github.com/repos/${RELEASE_REPO:-trakrf/platform}/releases?per_page=30" |
      jq -r '[.[] | select(.tag_name | startswith("mqtt-rpcd-"))][0].tag_name // empty')
    [ -n "$tag" ] || die "could not find the newest mqtt-rpcd release to check it knows a $MODEL"
    sha=${tag##*-g}
    git -C "$REPO" show "$sha:mqtt-rpc/internal/readerd/config.go" 2>/dev/null | grep -q READERD_MODEL ||
      die "the newest release ($tag) predates READERD_MODEL and would run this $MODEL as a CS463. Leave it on the build 'install' put there until a newer release is cut (git fetch --tags if one was)"
  fi
  step_ready "$place"
  (cd "$REPO" && sh deploy/edge/mqtt-rpc/update-to-release.sh "$READER")
}

step_recover_login() {   # log in the way a site operator would; it reboots the reader
  local out rc
  need_secret "${KEYU}_RECOVER_PASS"
  # By the alias, so the host key is the reader's own; and the exit code is kept, not lost in a pipe.
  out=$(SSHPASS=$(secret_get "${KEYU}_RECOVER_PASS") sshpass -e ssh -tt -o PubkeyAuthentication=no \
    -o PreferredAuthentications=password -o ConnectTimeout=10 "recover@$READER" < /dev/null 2>&1); rc=$?
  tr -d '\r' <<<"$out"
  [ $rc = 0 ] || die "the recover login failed (ssh exit $rc)"
}

ctl_prepare() {   # what ctl needs, checked where a failure can stop the step (ctl itself often runs inside $(...))
  local bin=${MQTT_RPCCTL:-$HERE/.bin/mqtt-rpcctl}
  need ORG_SLUG BROKER_HOST; need_secret BROKER_USER BROKER_PASS
  [ "$BROKER_TLS" != true ] || need BROKER_CA
  if [ ! -x "$bin" ] || [ -n "$(find "$REPO/mqtt-rpc" -name '*.go' -newer "$bin" -print -quit)" ]; then
    mkdir -p "$HERE/.bin"; (cd "$REPO/mqtt-rpc" && go build -o "$bin" ./cmd/mqtt-rpcctl) || die "could not build mqtt-rpcctl"
  fi
}
ctl() {   # ctl <place> <subcommand> [flags]: mqtt-rpcctl, built from this checkout, broker URL in the environment
  local topic=$ORG_SLUG/$1 sub=$2 bin=${MQTT_RPCCTL:-$HERE/.bin/mqtt-rpcctl} ca=()
  shift 2
  ctl_prepare
  [ "$BROKER_TLS" = true ] && ca=(-ca "$BROKER_CA")
  MQTT_URL=$(broker_url) "$bin" "$sub" -base "$topic" "${ca[@]}" "$@"
}
step_ctl() { [ $# -ge 2 ] || die "usage: ctl <reader> <place> <subcommand> [flags]"; ctl "$@"; }

step_ready() {   # ready <reader> <place>: wait for the daemon's own word, not a timer
  local place=${1:?usage: ready <reader> <place>} i line
  ctl_prepare
  for i in $(seq 1 90); do
    line=$(ctl "$place" status 2>&1 | tail -1)
    echo "$(date -u +%T) $(jq -r '"online=\(.online) \(.version) api=\(.health.api) golden=\(.health.golden_config)"' <<<"$line" 2>/dev/null || echo "$line")"
    jq -e '.online and .health.api == "healthy" and .health.golden_config == "applied"' <<<"$line" >/dev/null 2>&1 && return 0
    sleep 10
  done
  die "not ready after 15 minutes; see docs/runbooks/cs463-status-and-updates.md for what that line means"
}

antenna_problems() {   # antenna_problems <place>: a line per antenna the reader shut off, or the daemon lowered for it, and per error of no antenna
  ctl "$1" call -method Reader.GetStatus | jq -nr 'input | (.result // error("Reader.GetStatus failed"))
    | (.antenna_faults // [] | .[] | if .antenna == 0 then "READER ERROR \(.code) \(.detail // "")" else "FAULT antenna \(.antenna): \(.code) \(.detail // "")" end),
      (.power_reduced // [] | .[] | "LOWERED antenna \(.antenna): \(.requested_dbm) to \(.applied_dbm) dBm")'
}

step_health() {   # health <reader> <place>: the reader's own evidence, then its reads on the broker. No reads is an error
  local place=${1:?usage: health <reader> <place>} topic xdg n bad=0 ants
  topic=$ORG_SLUG/$place
  PORT=$BROKER_PORT remote PORT <<'EOF'
date -u +%T
echo "broker connections: $(netstat -tn | grep -c ":$PORT .*ESTABLISHED") (2 = vendor app + daemon; the vendor app connects with its first read)   $(systemctl show mqtt-rpcd -p NRestarts)"
if systemctl is-active --quiet systemd-journald; then
  journalctl -u mqtt-rpcd --no-pager | grep -oE '"message":"[^"]*"' | tail -4 | tr '\n' ' '; echo
  echo "daemon warn: $(journalctl -u mqtt-rpcd --no-pager | grep -c '"level":"warn"') error: $(journalctl -u mqtt-rpcd --no-pager | grep -c '"level":"error"')"
else
  # Seen on web application 1.4.92: the vendor app stops journald when it starts.
  echo "daemon log: NOT KEPT. systemd-journald is stopped on this reader, so the daemon's lines go nowhere"
fi
# Which file the vendor app logs to depends on its version; read both.
L='/opt/EmbeddedGlassFish/logs/CS463System.log /opt/EmbeddedGlassFish/logs/GlassFishServer.log'
echo "MAC errors: $(cat $L 2>/dev/null | grep -ac 'MAC Error')  lookupFromJars: $(cat $L 2>/dev/null | grep -ac lookupFromJars)"
cat $L 2>/dev/null | grep -a 'MAC Error' | tail -2 | cut -c1-200
cat $L 2>/dev/null | grep -a DataRate | tail -2 | cut -c1-90
cat $L 2>/dev/null | grep -a writeGPIOOutputPortState | sed -E 's/^([0-9-]+ [0-9:,]+).*Port ([0-9]) State ([01]).*/\1 port\2=\3/' | tail -6
EOF
  need_secret BROKER_USER BROKER_PASS
  xdg=$(umask 077; mktemp -d)   # mosquitto_sub reads its options file, so the credential stays out of argv
  { printf -- '-u %s\n-P %s\n' "$(secret_get BROKER_USER)" "$(secret_get BROKER_PASS)"
    [ "$BROKER_TLS" = true ] && printf -- '--cafile %s\n' "$BROKER_CA"; } > "$xdg/mosquitto_sub"
  n=$(XDG_CONFIG_HOME=$xdg mosquitto_sub -h "$BROKER_HOST" -p "$BROKER_PORT" -t "$topic" -t "$topic/reads" -W 20 2> "$xdg/err" | tee "$xdg/reads" | grep -vc heartBeatFlag)   # the heartbeat shares the reads topic and is not a read
  echo "reads on the broker in 20 s: $n   heartbeats: $(grep -c heartBeatFlag "$xdg/reads") (one every $HEARTBEAT_INTERVAL s)   antenna ports: $(grep -oE '"antennaPort":"?[0-9]+' "$xdg/reads" | sort | uniq -c | tr -s ' \n' ' ')"
  # A zero with an error beside it is the check failing to reach the broker, not a silent reader.
  if grep -v 'Timed out' "$xdg/err" | grep -q .; then echo "BROKER CHECK FAILED: $(grep -v 'Timed out' "$xdg/err" | head -2 | tr '\n' ' ')"; fi
  rm -rf "$xdg"
  [ "$n" -gt 0 ] || bad=1
  [ -z "${API_URL:-}" ] || platform_reads "$topic" || bad=1
  ants=$(antenna_problems "$place") || die "the daemon did not answer Reader.GetStatus"
  [ -z "$ants" ] || printf '%s\n' "$ants"
  case $ants in *"FAULT antenna"* | *"LOWERED antenna"*) echo 'Check that antenna, its cable and both connectors; see "Reduced power" in docs/runbooks/cs463-status-and-updates.md' ;; esac
  [ $bad = 0 ] || die "no reads from $READER: none on the broker, or none in the platform (see the lines above)"
  case $ants in *"FAULT antenna"*) die "an antenna on $READER is shut off (see the lines above)" ;; esac
}

set_power() {   # set_power <place> <antenna> <dBm>
  say "SetOperProfile antenna $2 $3 dBm"
  ctl "$1" call -method Reader.SetOperProfile -params "{\"antennas\":[{\"antenna\":$2,\"enabled\":true,\"power_dbm\":$3}]}"
}

step_rpc() {   # rpc <reader> <place>: a control round trip. It lowers the model's antenna 1 dB, then puts its power back
  local place=${1:?usage: rpc <reader> <place>} ant p v changed=1
  ant=$(model_antenna "$MODEL")
  say GetCapabilities; ctl "$place" call -method Reader.GetCapabilities
  # A power change clears the daemon's record of what it lowered, and why.
  v=$(antenna_problems "$place") || die "the daemon did not answer Reader.GetStatus"
  case $v in *"FAULT antenna"* | *"LOWERED antenna"*)
    echo "SKIPPED the power change: the daemon found a fault on an antenna of this reader (see health). Fix it, set the power with ctl, and run rpc again"
    return 0 ;;
  esac
  p=$(ctl "$place" call -method Reader.GetOperProfile | jq -er --argjson a "$ant" '.result.antennas[] | select(.antenna == $a and .enabled) | .power_dbm') || die "antenna $ant is not enabled on $READER"
  set_power "$place" "$ant" "$(jq -n "$p - 1")" || changed=0
  # Also after a failed change: one that timed out may still have landed.
  for v in 1 2 3 4; do
    set_power "$place" "$ant" "$p" && break
    [ "$v" != 4 ] || die "the power is NOT back: set antenna $ant to $p dBm with ctl"
    sleep 10
  done
  [ $changed = 1 ] || die "the reader refused a power change; antenna $ant is back at $p dBm"
  say GetOperProfile; ctl "$place" call -method Reader.GetOperProfile
}

step_gpo_pulse() {   # gpo_pulse <reader> <place> <port>: half a second on one output
  ctl "${1:?usage: gpo_pulse <reader> <place> <port>}" call -method Gpo.Set -params "{\"port\":${2:?port},\"on\":true,\"pulse_ms\":500}"
}

step_poweroff() {   # poweroff <reader> [check]: stop the daemon, drive every output off, then power off only if each was acked
  MODE=${1:-poweroff} remote MODE <<'EOF'
set -a; . /opt/trakrf/mqtt-rpcd.env; set +a; READER_API_USER=${READER_API_USER:-trakrf}
systemctl stop mqtt-rpcd && echo "mqtt-rpcd stopped"
ok=1
for p in 1 2 3 4; do
  r=$(printf 'data-urlencode = "username=%s"\ndata-urlencode = "password=%s"\n' "$(cq "$READER_API_USER")" "$(cq "$READER_API_PASS")" |
      curl -s -m10 --get "$B" --config - --data-urlencode command=directIOOutput --data-urlencode mode=run \
        --data-urlencode port=$p --data-urlencode oper_logic=0)
  case "$r" in *"<Ack>OK"*|*">OK<"*) echo "GPO $p off: OK" ;; *) echo "GPO $p off: FAILED (${#r} bytes)"; ok=0 ;; esac
done
if [ "$MODE" = poweroff ] && [ $ok = 1 ]; then sync; echo poweroff; systemctl poweroff
elif [ $ok = 0 ]; then echo "NOT powering off: an OFF was not acked"; systemctl start mqtt-rpcd; exit 1
else echo "check only: mqtt-rpcd is left STOPPED"; fi
EOF
}

"step_$STEP" "$@"
