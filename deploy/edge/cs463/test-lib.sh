#!/usr/bin/env bash
# Offline self-check of the commissioning scripts: no reader, no network.
# Run by `just test-commission`.
set -u
HERE=$(cd "$(dirname "$0")" && pwd)
T=$(mktemp -d)
trap 'rm -rf "$T"' EXIT
fail=0
eq() { [ "$2" = "$3" ] || { echo "FAIL $1: got '$2', want '$3'"; fail=1; }; }

cat > "$T/commission.env" <<EOF
ORG_SLUG=acme
BROKER_HOST=broker.example
BROKER_TLS=false
BROKER_PORT=1883
API_URL=
SECRETS_FILE=$T/secrets.env
DHCP_LEASES_CMD='cat $T/leases'
EOF
export COMMISSION_ENV="$T/commission.env" SSH_CONFIG="$T/ssh_config"
# shellcheck source=deploy/edge/cs463/lib.sh
. "$HERE/lib.sh"
load_settings

# settings: file values win, the rest default
eq "setting from file" "$BROKER_PORT" 1883
eq "default factory ip" "$FACTORY_IP" 192.168.25.160
eq "default net mode" "$NET_MODE" dhcp

# need: an empty setting stops the step and names itself
out=$( (need ORG_SLUG API_URL) 2>&1 ); eq "need exit" $? 2
case "$out" in *API_URL*) ;; *) echo "FAIL need: '$out' does not name API_URL"; fail=1 ;; esac
(need ORG_SLUG BROKER_HOST) || { echo "FAIL need: set variables refused"; fail=1; }

# reader key: model and MAC, nothing else accepted
reader_parse cs203x-0a1b2c
eq model "$MODEL" cs203x
eq mac6 "$MAC6" 0a1b2c
eq mac "$MAC" 00:05:7B:0A:1B:2C
eq keyu "$KEYU" CS203X_0A1B2C
eq svc "$SVC" ethernet_00057b0a1b2c_cable
eq "a key in capitals is lowered" "$(reader_parse CS463-0A1B2C 2>/dev/null; echo "$READER $KEYU $SVC")" "cs463-0a1b2c CS463_0A1B2C ethernet_00057b0a1b2c_cable"
(reader_parse foo-123456) 2>/dev/null; eq "unknown model refused" $? 2
(reader_parse cs463-12345) 2>/dev/null; eq "short mac refused" $? 2
eq "cs463 antenna" "$(model_antenna cs463)" 1
eq "cs203x antenna" "$(model_antenna cs203x)" 4

# secrets: one 0600 file, a name is written once, values are never sourced
eq "absent secret" "$(secret_get NOPE)" ""
secret_put CS203X_0A1B2C_WEB_PASS 'first'
secret_put CS203X_0A1B2C_WEB_PASS 'second'
eq "first write wins" "$(secret_get CS203X_0A1B2C_WEB_PASS)" first
eq "one line" "$(grep -c '^CS203X_0A1B2C_WEB_PASS=' "$T/secrets.env")" 1
eq "mode" "$(stat -c %a "$T/secrets.env")" 600
secret_put BROKER_PASS 'p@ss w&rd/1'
eq "raw value" "$(secret_get BROKER_PASS)" 'p@ss w&rd/1'
out=$( (need_secret BROKER_PASS BROKER_USER) 2>&1 ); eq "need_secret exit" $? 2
case "$out" in *BROKER_USER*) ;; *) echo "FAIL need_secret: '$out' does not name BROKER_USER"; fail=1 ;; esac
p=$(gen_pass 24); eq "password length" "${#p}" 24
case "$p" in *[!A-Za-z0-9]*) echo "FAIL gen_pass: not alphanumeric"; fail=1 ;; esac

# a hand-written secrets file with no final newline and loose permissions is repaired, not corrupted
keep=$SECRETS_FILE; SECRETS_FILE=$T/hand.env
printf 'HAND=abc' > "$SECRETS_FILE"; chmod 644 "$SECRETS_FILE"
secret_put NEWONE zzz
eq "hand-written value intact" "$(secret_get HAND)" abc
eq "new value readable" "$(secret_get NEWONE)" zzz
eq "mode tightened" "$(stat -c %a "$SECRETS_FILE")" 600
(secret_put EMPTY '') 2>/dev/null; eq "an empty secret is refused" $? 2
eq "and not stored" "$(grep -c '^EMPTY=' "$SECRETS_FILE")" 0
SECRETS_FILE=$keep

# broker url: credentials are URL-encoded, scheme follows BROKER_TLS
secret_put BROKER_USER 'reader user'
eq "broker url" "$(broker_url)" 'mqtt://reader%20user:p%40ss%20w%26rd%2F1@broker.example:1883'
# shellcheck disable=SC2034  # read by broker_url
BROKER_TLS=true
eq "tls scheme" "$(broker_url | cut -d: -f1)" mqtts

# leases: dnsmasq table -> address, by MAC in either case; no entry is an error
printf '1764547200 00:05:7b:0a:1b:2c 192.168.8.141 csl-7b0a1b2c 01:00:05:7b:0a:1b:2c\n1764547300 aa:bb:cc:dd:ee:ff 192.168.8.150 other *\n' > "$T/leases"
eq "lease ip" "$(lease_ip 00:05:7B:0A:1B:2C)" 192.168.8.141
lease_ip 00:05:7B:00:00:01 >/dev/null; eq "no lease" $? 1

# ssh alias: one Host block per reader, updated in place, no jump host
alias_set cs203x-0a1b2c 192.168.25.160 >/dev/null
alias_set cs203x-0a1b2c 192.168.8.141 >/dev/null
eq "one host block" "$(grep -c '^Host cs203x-0a1b2c$' "$T/ssh_config")" 1
eq "address updated" "$(grep -A1 '^Host cs203x-0a1b2c$' "$T/ssh_config" | tail -1 | tr -s ' ')" " HostName 192.168.8.141"
eq "host key alias" "$(grep -c 'HostKeyAlias cs203x-0a1b2c' "$T/ssh_config")" 1
eq "no jump host" "$(grep -c ProxyJump "$T/ssh_config")" 0
# a block edited by hand (tab indent, User first, lower-case keyword) is updated in place, and ssh reads the new address
printf 'Host cs463-aabbcc\n\tUser root\n\thostname 192.168.25.160\n\tHostKeyAlias cs463-aabbcc\nHost cs463-ddeeff\n    HostName 192.168.8.7\n' > "$T/hand_config"
SSH_CONFIG=$T/hand_config alias_set cs463-aabbcc 192.168.8.150 >/dev/null
eq "a hand-edited block stays one block" "$(grep -c '^Host cs463-aabbcc$' "$T/hand_config")" 1
eq "ssh reads the new address" "$(ssh -G -F "$T/hand_config" cs463-aabbcc 2>/dev/null | awk '$1 == "hostname" {print $2}')" 192.168.8.150
eq "the next reader's block is untouched" "$(ssh -G -F "$T/hand_config" cs463-ddeeff 2>/dev/null | awk '$1 == "hostname" {print $2}')" 192.168.8.7
# a Host line with a second name is the reader's block too; a block that names the reader only in a comment is not
printf 'Host cs463-aabbcc dock3\n    HostName 192.168.25.160\nHost dock1 # was cs463-aabbcc\n    HostName 192.168.8.9\n' > "$T/names_config"
SSH_CONFIG=$T/names_config alias_set cs463-aabbcc 192.168.8.150 >/dev/null
eq "a Host line with a second name gets no second block" "$(grep -c '^Host' "$T/names_config")" 2
eq "ssh reads the new address through it" "$(ssh -G -F "$T/names_config" cs463-aabbcc 2>/dev/null | awk '$1 == "hostname" {print $2}')" 192.168.8.150
eq "a block with the key in a comment is untouched" "$(ssh -G -F "$T/names_config" dock1 2>/dev/null | awk '$1 == "hostname" {print $2}')" 192.168.8.9
# a Host line with the key in quotes is the reader's block too
printf 'Host "cs463-aabbcc"\n    HostName 192.168.25.160\n' > "$T/quoted_config"
SSH_CONFIG=$T/quoted_config alias_set cs463-aabbcc 192.168.8.150 >/dev/null
eq "a Host line with the key in quotes gets no second block" "$(grep -c '^Host' "$T/quoted_config")" 1
eq "ssh reads the new address through the quotes" "$(ssh -G -F "$T/quoted_config" cs463-aabbcc 2>/dev/null | awk '$1 == "hostname" {print $2}')" 192.168.8.150

# platform steps: an API failure stops the step where it happens, with no write after it
# shellcheck source=deploy/edge/cs463/platform.sh
. "$HERE/platform.sh"
CALLS=$T/calls
# shellcheck disable=SC2317  # called by platform.sh, not from here
curl() {   # stands in for the platform; STUB picks what is broken
  local a method=GET url=''
  for a in "$@"; do case $a in http*) url=${a#http://api.example} ;; GET | POST | PATCH | DELETE) method=$a ;; esac; done
  case $url in */auth/login) method=POST ;; esac
  echo "$method $url" >> "$CALLS"
  case "$STUB:$method $url" in
    *":POST /api/v1/auth/login") printf '{"data":{"access_token":"tok"}}' ;;
    *":GET /api/v1/users/me") printf '{"data":{"current_org":{"identifier":"acme"}}}\n200' ;;
    "list-down:GET /api/v1/scan-devices"*) printf 'error code: 502\n502' ;;
    *":GET /api/v1/scan-devices?"*) printf '{"data":[]}\n200' ;;
    "create-conflict:POST /api/v1/scan-devices") printf '{"title":"publish_topic already in use"}\n409' ;;
    "reads:GET /api/v1/reads/stream"*) printf 'event: upsert\ndata: {}\n\n' ;;
    "gpo-acked:GET http://localhost/API") printf '<Ack>OK</Ack>' ;;
    *) printf '{"data":{"id":7}}\n201' ;;
  esac
}
# shellcheck disable=SC2034  # read by platform.sh
API_URL=http://api.example
secret_put API_EMAIL someone@example.com; secret_put API_PASSWORD pw
reader_parse cs463-0a1b2c
STUB=list-down; : > "$CALLS"
out=$( (step_register dock-1) 2>&1 ); eq "register stops when the device list fails" $? 2
case "$out" in *"HTTP 502"*) ;; *) echo "FAIL register: '$out' does not show the 502"; fail=1 ;; esac
eq "no create after a failed lookup" "$(grep -c '^POST /api/v1/scan-devices' "$CALLS")" 0
STUB=create-conflict; : > "$CALLS"
out=$( (step_register dock-1) 2>&1 ); eq "register stops when the create is refused" $? 2
eq "nothing after the refused create" "$(tail -1 "$CALLS")" "POST /api/v1/scan-devices"

# health and poweroff end in an error when they found one. Stand-ins: ssh for the
# reader, mosquitto_sub for the broker, and the curl above for the platform.
# shellcheck disable=SC2317,SC2329  # called by commission.sh, not from here
ssh() {   # the script `remote` sends is swallowed; SSH_STUB=run runs it here, under bash. Only for a script that is safe to run here
  local cmd; for cmd; do :; done
  if [ "${SSH_STUB:-}" = run ]; then eval "${cmd//sh -/bash -}"; else cat > /dev/null; fi
}
# shellcheck disable=SC2317,SC2329
mosquitto_sub() { printf '%s' "${BROKER_SAYS:-}"; }
# shellcheck disable=SC2317,SC2329
systemctl() { :; }
export -f curl ssh mosquitto_sub systemctl; export STUB CALLS
# mqtt-rpcctl: answers GetStatus with $STATUS and records every power it is asked to set
cat > "$T/mqtt-rpcctl" <<'EOF'
#!/usr/bin/env bash
case "$*" in
  *GetStatus*) printf '%s\n' "$STATUS" ;;
  *GetOperProfile*) echo '{"result":{"antennas":[{"antenna":1,"enabled":true,"power_dbm":27.5}]}}' ;;
  *SetOperProfile*) grep -oE '"power_dbm":[0-9.]+' <<<"$*" >> "$POWERS"
    case " ${FAIL_SETS:-} " in *" $(wc -l < "$POWERS") "*) echo "reader busy" >&2; exit 1 ;; esac
    echo '{"result":{}}' ;;
esac
EOF
chmod +x "$T/mqtt-rpcctl"; export MQTT_RPCCTL=$T/mqtt-rpcctl POWERS=$T/powers STATUS='{"result":{"reading":true}}'
health() { bash "$HERE/commission.sh" health cs463-0a1b2c dock-1 2>&1 < /dev/null; }
a_read=$'{"tags":[{"epc":"E280"}]}\n'
sed 's|^API_URL=.*|API_URL=http://api.example|' "$T/commission.env" > "$T/api.env"
STUB=none
out=$(health); eq "health fails with no reads on the broker" $? 2
out=$(BROKER_SAYS=$'{"heartBeatFlag":true}\n' health); eq "a heartbeat alone is not a read" $? 2
out=$(BROKER_SAYS=$a_read health); eq "health passes with one read" $? 0
out=$(BROKER_SAYS=$a_read COMMISSION_ENV=$T/api.env health); eq "health fails with no tag update in the platform" $? 2
STUB=reads
out=$(BROKER_SAYS=$a_read COMMISSION_ENV=$T/api.env health); eq "health passes with reads in both" $? 0
# a wrapper may read these two lines: their text stays as it is
eq "broker line" "$(grep -oE 'reads on the broker in 20 s: [0-9]+' <<<"$out")" "reads on the broker in 20 s: 1"
eq "platform line" "$(grep -oE 'platform: [0-9]+ tag updates' <<<"$out")" "platform: 1 tag updates"
fault='{"result":{"reading":true,"antenna_faults":[{"antenna":2,"code":"0309","detail":"Reverse Power Too High"}]}}'
lowered='{"result":{"reading":true,"power_reduced":[{"antenna":1,"requested_dbm":30,"applied_dbm":27}]}}'
export BROKER_SAYS=$a_read
out=$(STATUS=$fault health); eq "health fails with an antenna shut off" $? 2
eq "and names it" "$(grep -c '^FAULT antenna 2: 0309' <<<"$out")" 1
out=$(STATUS=$lowered health); eq "health passes with an antenna lowered" $? 0
eq "but shows it" "$(grep -c '^LOWERED antenna 1: 30 to 27 dBm' <<<"$out")" 1
out=$(STATUS='{"error":{"message":"reader busy"}}' health); eq "an error is not a clean status" $? 2
out=$(STATUS='' health); eq "nor is no answer" $? 2
# an error of no antenna stays listed until the vendor app restarts; the reader is fine
other='{"result":{"reading":true,"antenna_faults":[{"antenna":0,"code":"0316","detail":"not an antenna mismatch"},{"antenna":0,"code":"0317"}]}}'
out=$(STATUS=$other health); eq "health passes with an error of no antenna" $? 0
eq "but shows it" "$(grep '^READER ERROR' <<<"$out" | tr '\n' '|')" "READER ERROR 0316 not an antenna mismatch|READER ERROR 0317 |"
eq "and sends nobody to a cable" "$(grep -c '^Check that' <<<"$out")" 0
unset BROKER_SAYS
# rpc puts back the power it found, and leaves one the daemon lowered alone
rpc() { : > "$POWERS"; bash "$HERE/commission.sh" rpc cs463-0a1b2c dock-1 2>&1 < /dev/null; }
out=$(rpc); eq "rpc runs" $? 0
eq "rpc puts the power back" "$(tr '\n' ' ' < "$POWERS")" '"power_dbm":26.5 "power_dbm":27.5 '
out=$(STATUS=$lowered rpc); eq "rpc on a lowered antenna is no error" $? 0
eq "rpc keeps the lowered power" "$(cat "$POWERS")" ""
out=$(STATUS=$other rpc); eq "rpc runs beside an error of no antenna" "$(wc -l < "$POWERS")" 2
# shellcheck disable=SC2317,SC2329
sleep() { :; }; export -f sleep
out=$(FAIL_SETS=2 rpc); eq "rpc tries again to put the power back" "$? $(tail -1 "$POWERS")" '0 "power_dbm":27.5'
out=$(FAIL_SETS="2 3 4 5 6 7 8 9" rpc); eq "rpc fails when it cannot" $? 2
eq "and says which power to set" "$(grep -c '27.5 dBm' <<<"$(tail -1 <<<"$out")")" 1
out=$(FAIL_SETS=1 rpc); eq "rpc fails when the first change does" "$? $(tail -1 "$POWERS")" '2 "power_dbm":27.5'
unset -f sleep
unset MQTT_RPCCTL
# `check` only: it never reaches the power-off line, so this is safe to run here
poweroff_check() { SSH_STUB=run bash "$HERE/commission.sh" poweroff cs463-0a1b2c check 2>&1 < /dev/null; }
STUB=gpo-acked
out=$(poweroff_check); eq "poweroff check passes when every OFF is acked" $? 0
STUB=none
out=$(poweroff_check); eq "poweroff fails when an OFF is not acked" $? 1
case "$out" in *"NOT powering off"*) ;; *) echo "FAIL poweroff: '$out' does not say NOT powering off"; fail=1 ;; esac
unset -f curl ssh mosquitto_sub systemctl

# the dispatcher refuses a bad step or reader before it reads settings or touches the network
out=$(COMMISSION_ENV=/nonexistent bash "$HERE/commission.sh" 2>&1); eq "no args exit" $? 2
case "$out" in *"steps:"*baseline*) ;; *) echo "FAIL usage: no step list in '$out'"; fail=1 ;; esac
COMMISSION_ENV=/nonexistent bash "$HERE/commission.sh" nosuchstep cs463-0a1b2c >/dev/null 2>&1; eq "unknown step exit" $? 2
out=$(COMMISSION_ENV=/nonexistent bash "$HERE/commission.sh" baseline bogus 2>&1); eq "bad reader exit" $? 2
case "$out" in *"reader must be"*) ;; *) echo "FAIL bad reader: '$out'"; fail=1 ;; esac

# the one-reader wrapper, beside a stand-in commission.sh that only records its step; ssh and sleep are stand-ins too
mkdir "$T/one"; cp "$HERE/commission-one.sh" "$T/one/"
cat > "$T/one/commission.sh" <<'EOF'
#!/bin/sh
echo "$1" >> "$T/steps"
EOF
chmod +x "$T/one/commission.sh"
# shellcheck disable=SC2317,SC2329  # called by commission-one.sh, not from here
ssh() { echo try >> "$T/ssh-tries"; [ -n "${SSH_UP:-}" ]; }   # the reader answers only when SSH_UP is set
# shellcheck disable=SC2317,SC2329
sleep() { :; }
export -f ssh sleep; export T
one() { : > "$T/steps"; : > "$T/ssh-tries"; timeout 10 bash "$T/one/commission-one.sh" cs463-0a1b2c dock-1 dock Dock 2>&1; }
eq "the usage ends with the resume example" "$(bash "$HERE/commission-one.sh" | tail -1)" '#   FROM=install ./commission-one.sh cs463-aabbcc dock-door-3 dock "Dock"'
out=$(FROM="first link" one < /dev/null); eq "a FROM that names two steps is refused" $? 1
case "$out" in *"FROM must be one of"*) ;; *) echo "FAIL bad FROM: '$out' does not list the steps"; fail=1 ;; esac
eq "and no step ran" "$(cat "$T/steps")" ""
out=$(FROM=seed one < /dev/null); eq "the SSH wait after seed gives up" $? 1
eq "after 60 tries" "$(grep -c try "$T/ssh-tries")" 60
case "$out" in *"FROM=install ./commission-one.sh cs463-0a1b2c dock-1 dock \"Dock\""*) ;; *) echo "FAIL SSH wait: no resume line in '$out'"; fail=1 ;; esac
out=$(yes '' | SSH_UP=1 FROM=seed one); eq "a reader that answers SSH lets the run go on" $? 0
eq "to the last step" "$(tr '\n' ' ' < "$T/steps")" "seed install recover ready release health rpc poweroff "
unset -f ssh sleep

# nothing site-specific is committed: no bench or site subnet, no home directory, no cluster access
# (/home/root is root's home on the reader, the one /home path that belongs here)
if grep -rnEi '192\.168\.(8|112)\.|/home/[^r]|kubectl|just ops|ProxyJump|trakrf\.id' \
    --include='*.sh' --include='*.py' --include='*.example' --exclude=test-lib.sh "$HERE"; then
  echo "FAIL: site-specific value in the commissioning scripts"; fail=1
fi

[ $fail = 0 ] && echo "lib: ok"
exit $fail
