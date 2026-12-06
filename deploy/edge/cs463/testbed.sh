# shellcheck shell=bash
# shellcheck disable=SC2153,SC2154  # settings, reader globals and helpers come from lib.sh and commission.sh
# The steps that are not part of commissioning a reader: undoing it on a bench
# unit, and one ad-hoc call to the vendor API. Sourced by commission.sh.

step_factory_restore() {   # TESTBED ONLY. Undo commissioning: the reader goes back to its factory backup, address and password
  local backup=$BACKUP_DIR/$READER-factory.tgz addr out found='' bench pub=${SSH_PUBKEY:-$HOME/.ssh/id_ed25519.pub}
  bench=$(reader_ip)
  [ "${YES:-}" = 1 ] || die "this removes the daemon and every setting from $READER and returns it to $FACTORY_IP with the factory password. Re-run with YES=1"
  [ -s "$backup" ] || die "no factory backup at $backup"
  if ! rssh true 2>/dev/null; then   # a run that stopped partway may have left it on the factory address already
    alias_set "$READER" "$FACTORY_IP" > /dev/null
    if ! rssh true 2>/dev/null; then
      alias_set "$READER" "$bench" > /dev/null
      die "cannot reach $READER over SSH on $bench or on $FACTORY_IP (is it rebooting?). The alias is unchanged"
    fi
    echo "found $READER on $FACTORY_IP"; bench=$FACTORY_IP
  fi
  say "daemon, its units and the recover login off the reader"
  # shellcheck disable=SC2016
  rssh 'systemctl disable --now mqtt-rpcd mqtt-rpcd-guard.timer mqtt-rpcd-guard.service >/dev/null 2>&1
rm -f /etc/systemd/system/mqtt-rpcd.service /etc/systemd/system/mqtt-rpcd-guard.service /etc/systemd/system/mqtt-rpcd-guard.timer
systemctl daemon-reload
userdel recover 2>/dev/null; rm -f /etc/sudoers.d/trakrf-recover
sed -i "/^# BEGIN trakrf recover/,/^# END trakrf recover/d" /etc/ssh/sshd_config
rm -rf /opt/trakrf; echo "daemon removed: $(ls /opt/trakrf 2>&1 | head -1)"'
  say "factory config back"
  # The vendor app is stopped first so it cannot write its own copy over the
  # restore, and it is not started again by hand: only the reboot below does that.
  # shellcheck disable=SC2016
  rssh 'E=/opt/EmbeddedGlassFish; systemctl stop embeddedglassfish; killall -9 java 2>/dev/null
rm -rf $E/.restore && mkdir $E/.restore && tar -C $E/.restore -xzf - && rm -rf $E/config $E/cert &&
mv $E/.restore/config $E/.restore/cert $E/ && rmdir $E/.restore && echo "config and cert restored"' < "$backup" || die "restore failed; the reader may be without its config"
  rssh 'sync; (sleep 1; systemctl reboot) >/dev/null 2>&1 &'; echo "reboot sent $(date -u +%T)"
  sleep 60
  # Where it settles is the vendor app's doing: it boots on its bench lease and,
  # once the app is up, may re-apply the restored (factory) address. So wait for
  # the app itself to answer, on either address, before touching anything.
  for _ in $(seq 1 96); do
    for addr in "$FACTORY_IP" "$bench"; do
      curl -s -m 5 "http://$addr/API?command=bogus" 2>/dev/null | grep -q '<Error' && { found=$addr; break 2; }
    done
    sleep 5
  done
  [ -n "$found" ] || die "the vendor app answered on neither $bench nor $FACTORY_IP in 8 minutes. It may be wedged: reboot the reader and run this step again"
  alias_set "$READER" "$found"
  rssh true || die "$READER answers /API at $found but not SSH with this machine's key"
  say "factory web password"   # a backup taken after `access` ran holds the new one
  W=$(secret_get "${KEYU}_WEB_PASS") remote W <<'EOF' || die "could not log in to put the factory web password back"
if api_login root csl; then echo "web password: already the factory one"
elif api_login root "$W"; then echo "web password back to factory: $(api setUserPassword --data-urlencode username=root --data-urlencode password=csl | ack)"
else echo "web login refused with both the factory and the stored password"; exit 1; fi
api logout >/dev/null
EOF
  if [ "$(reader_ip)" != "$FACTORY_IP" ]; then
    say "factory address and DNS"
    out=$(net_switch "dhcpmode=0&ip=$FACTORY_IP&mask=255.255.255.0&gateway=${FACTORY_IP%.*}.1&dns_server1=8.8.8.8&dns_server2=${FACTORY_IP%.*}.1" csl) || die "address change not sent: $out"
    echo "$out" | tail -1
    net_confirm "$FACTORY_IP"
  fi
  say "factory SSH password, and this machine's key off the reader (last: after this only the factory password gets in)"
  # shellcheck disable=SC2016
  rssh 'read -r K; f=/home/root/.ssh/authorized_keys; printf "root:csl\n" | chpasswd || exit 1
grep -vxF "$K" $f > $f.new; if [ -s $f.new ]; then mv $f.new $f; else rm -f $f $f.new; fi; echo "ssh access reset"' < "$pub" ||
    die "could not reset SSH access; this machine's key may still be on the reader"
  ADDR=$FACTORY_IP step_baseline
}

step_api() {   # api <reader> <command> [name=value…]: one vendor /API call as root, for a look at what the reader holds
  local c=${1:?usage: api <reader> <command> [name=value…]} a=() kv
  shift; for kv in "$@"; do a+=(--data-urlencode "$kv"); done
  api_open; api "$c" "${a[@]}" | sed -E 's/></>\n</g; s/(password=")[^"]*/\1…/g'; echo; api_close
}
