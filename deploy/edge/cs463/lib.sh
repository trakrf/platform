# shellcheck shell=bash
# shellcheck disable=SC2034,SC2153  # globals are set here for commission.sh, and settings arrive from the sourced file
# Shared helpers for commission.sh. Sourced, never run. HERE is the caller's
# directory. Everything site-specific comes from the settings file; every
# secret comes from the secrets file, which is read one name at a time and
# never sourced (a broker password is not shell syntax).

die() { echo "commission: $*" >&2; exit 2; }

load_settings() {
  local env=${COMMISSION_ENV:-$HERE/commission.env}
  [ -r "$env" ] || die "no settings file at $env (copy commission.env.example and fill it in)"
  # shellcheck disable=SC1090
  . "$env"
  : "${FACTORY_IP:=192.168.25.160}" "${BROKER_PORT:=8883}" "${BROKER_TLS:=true}" "${NET_MODE:=dhcp}"
  : "${DHCP_LEASES_CMD:=sudo cat /var/lib/NetworkManager/dnsmasq-br-demo.leases}"
  : "${DHCP_HOSTS_FILE:=/etc/NetworkManager/dnsmasq-shared.d/dhcp-hosts-trakrf.conf}"
  : "${DHCP_RELOAD:=sudo nmcli con up br-demo}"
  : "${BACKUP_DIR:=$HOME/reader-backups}" "${SECRETS_FILE:=$HOME/.config/trakrf/reader-secrets.env}"
  : "${SERVER_ID:=TrakRF mqtt-rpc MQTT Server}" "${EVENT_ID:=TrakRF mqtt-rpc Event}"   # the daemon's own names
  : "${HEARTBEAT_ID:=TrakRF mqtt-rpc Heartbeat}" "${HEARTBEAT_FORMAT_ID:=TrakRF mqtt-rpc Heartbeat Format}"
  # seconds; the vendor app refuses less than 30. The daemon sets the heartbeat
  # back to 30 at its next start, so another value here does not last.
  : "${HEARTBEAT_INTERVAL:=30}"
  : "${OPERATOR_DESC:=Site operator (network and RFID settings)}"
  [ -n "${OUTPUT_METADATA:-}" ] || OUTPUT_METADATA='{"mode":"presence","age_out_seconds":2}'
  # Vendor permission maps (name=level) for the two accounts `setup` creates.
  : "${DAEMON_RIGHTS:=AccessMode=3 CapturePointName=3 CloudServer=3 CompanyLabel=3 ConfigurationBackupRestore=0 ConfigureLNAGain=3 CustomEmbeddedApplication=3 DataFormat=3 DisplayFormat=3 DownloadLogFile=4 EthernetWiFiConfiguration=3 Event=3 FirmwareUpgrade=0 ForceLogout=4 FrequencyConfiguration=3 HeartBeatNotification=3 IOPortControl=7 LogFileConfiguration=3 MemoryInformation=3 OperationProfile=3 PowerUpNotification=3 ReadTag=4 ReaderErrorNotification=3 ReaderId=3 RebootSystem=4 ResultantAction=3 SSLCertificate=3 ScheduledReboot=3 Status=1 TagDatabase=3 TagFilter=3 TagGroup=3 TagInventory=1 TimeSetting=3 Trigger=3 UserManagement=0 WriteTag=4}"
  : "${OPERATOR_RIGHTS:=AccessMode=3 CapturePointName=3 CloudServer=0 CompanyLabel=1 ConfigurationBackupRestore=0 ConfigureLNAGain=3 CustomEmbeddedApplication=1 DataFormat=0 DisplayFormat=1 DownloadLogFile=4 EthernetWiFiConfiguration=3 Event=0 FirmwareUpgrade=0 ForceLogout=0 FrequencyConfiguration=3 HeartBeatNotification=1 IOPortControl=1 LogFileConfiguration=1 MemoryInformation=1 OperationProfile=3 PowerUpNotification=1 ReadTag=4 ReaderErrorNotification=1 ReaderId=1 RebootSystem=4 ResultantAction=0 SSLCertificate=1 ScheduledReboot=1 Status=1 TagDatabase=1 TagFilter=3 TagGroup=1 TagInventory=1 TimeSetting=3 Trigger=0 UserManagement=0 WriteTag=4}"
  SECRETS_FILE=${SECRETS_FILE/#\~/$HOME}; BACKUP_DIR=${BACKUP_DIR/#\~/$HOME}
}

# need VAR...: stop before touching a reader if a setting is missing.
need() {
  local v
  for v in "$@"; do [ -n "${!v:-}" ] || die "setting $v is empty (see commission.env.example)"; done
}

secret_get() { [ -r "$SECRETS_FILE" ] && sed -n "s/^$1=//p" "$SECRETS_FILE" | head -1; }

need_secret() {
  local n
  for n in "$@"; do [ -n "$(secret_get "$n")" ] || die "secret $n is missing from $SECRETS_FILE"; done
}

# secret_put NAME VALUE: append once. An existing name is left alone, so a
# re-run never replaces a password a reader already has.
secret_put() {
  [ -n "$2" ] || die "refusing to store an empty value for $1"
  if [ ! -e "$SECRETS_FILE" ]; then
    mkdir -p "$(dirname "$SECRETS_FILE")"
    (umask 077; : > "$SECRETS_FILE")
  fi
  chmod 600 "$SECRETS_FILE"
  grep -q "^$1=" "$SECRETS_FILE" && return 0
  # A file edited by hand may lack its final newline; appending would glue two secrets together.
  [ -z "$(tail -c1 "$SECRETS_FILE")" ] || echo >> "$SECRETS_FILE"
  printf '%s=%s\n' "$1" "$2" >> "$SECRETS_FILE"
}

# Alphanumeric only: reader passwords travel in query strings.
gen_pass() { openssl rand -base64 96 | tr -dc 'A-Za-z0-9' | head -c "${1:-24}"; }

# reader_parse cs463-xxyyzz | cs203x-xxyyzz -> READER MODEL MAC6 MAC KEYU SVC
reader_parse() {
  local key=${1:-}; key=${key,,}   # a key typed off the label in capitals names the same reader
  [[ $key =~ ^(cs463|cs203x)-([0-9a-f]{6})$ ]] ||
    die "reader must be cs463-xxyyzz or cs203x-xxyyzz (last three MAC octets); got '${1:-}'"
  READER=$key; MODEL=${BASH_REMATCH[1]}; MAC6=${BASH_REMATCH[2]}
  local u=${MAC6^^}
  MAC=00:05:7B:${u:0:2}:${u:2:2}:${u:4:2}
  KEYU=${MODEL^^}_$u
  SVC=ethernet_00057b${MAC6}_cable
}

# The antenna the daemon arms first. A CS203X has ports 3 (external) and 4
# (internal); a CS463 has 1-4.
model_antenna() { case $1 in cs203x) echo 4 ;; *) echo 1 ;; esac; }

# lease_ip MAC: the address the bench DHCP server gave that MAC (dnsmasq lease
# format: expiry mac ip host id). Exit 1 when it has none.
lease_ip() {
  local ip
  ip=$(eval "$DHCP_LEASES_CMD" 2>/dev/null | awk -v m="${1,,}" 'tolower($2)==m {ip=$3} END {print ip}')
  [ -n "$ip" ] && echo "$ip"
}

# mqtt[s]://user:pass@host:port for mqtt-rpcctl's MQTT_URL. Credentials go to
# python on stdin, never argv.
broker_url() {
  local scheme=mqtt
  [ "$BROKER_TLS" = true ] && scheme=mqtts
  printf '%s\n%s\n' "$(secret_get BROKER_USER)" "$(secret_get BROKER_PASS)" | python3 -c '
import sys, urllib.parse as u
user, pw = (l.rstrip("\n") for l in sys.stdin.readlines()[:2])
print("%s://%s:%s@%s:%s" % (sys.argv[1], u.quote(user, safe=""), u.quote(pw, safe=""), sys.argv[2], sys.argv[3]))' \
    "$scheme" "$BROKER_HOST" "$BROKER_PORT"
}

# alias_set READER IP: one Host block per reader in the SSH config, re-pointed
# as the reader moves. HostKeyAlias keys the host key to the reader, since every
# factory reader starts on the same address.
alias_set() {
  local cfg=${SSH_CONFIG:-$HOME/.ssh/config}
  mkdir -p "$(dirname "$cfg")"; touch "$cfg"
  python3 - "$cfg" "$1" "$2" <<'EOF'
import re, shlex, sys
path, host, ip = sys.argv[1:4]
lines = open(path).readlines()
# ssh reads a keyword in any letter case and with any indent, and a Host line can
# hold more names and a comment, so a block edited by hand is found too. Only its
# HostName value changes.
# shortcut: a block with no HostName line gets a second block, which ssh then reads.
# limit: a key inside a pattern ("cs463-*") is not found. A name with a "#" in it ends at the "#".
mine = found = False
for i, line in enumerate(lines):
    try:
        words = shlex.split(line.replace('=', ' ', 1), comments=True)   # ssh also reads Keyword=value
    except ValueError:   # an unbalanced quote: ssh refuses the whole file, so the line stays
        continue
    key = words[0].lower() if words else ''
    if key in ('host', 'match'):
        mine = key == 'host' and host in words[1:]
    elif mine and key == 'hostname':
        lines[i] = re.sub(r'(?i)(hostname[ \t=]+)\S+', lambda m: m.group(1) + ip, line, count=1)
        mine, found = False, True
if not found:
    lines.append('\nHost %s\n    HostName %s\n    User root\n    HostKeyAlias %s\n' % (host, ip, host))
open(path, 'w').write(''.join(lines))
print('ssh alias %s -> %s' % (host, ip))
EOF
}
