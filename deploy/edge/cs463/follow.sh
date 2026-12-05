#!/bin/sh
# shellcheck disable=SC2016  # the single-quoted scripts run on the reader
# Follow mqtt-rpcd's health/recovery journal lines on a reader across reboots.
# Emits each new matching line once, plus a line when the boot id changes or the
# reader stops answering SSH.
H=${1:?usage: follow.sh <reader>}
SEEN=$(mktemp)
last_boot=""
down=0
while :; do
  out=$(timeout 25 ssh -o BatchMode=yes -o ConnectTimeout=8 "$H" '
    echo "BOOT $(cat /proc/sys/kernel/random/boot_id) up=$(cut -d. -f1 /proc/uptime)"
    journalctl -u mqtt-rpcd -b --no-pager -o cat 2>/dev/null |
      grep -E "\"component\":\"health\"|auto-recovery|reconcile|panic|fatal|\"level\":\"error\"" |
      sed -E "s/.*\"time\":\"([^\"]*)\".*\"message\":\"([^\"]*)\".*/\1 \2/; s/^(\{.*)$/\1/" |
      cut -c1-200' 2>/dev/null) || out=""
  if [ -z "$out" ]; then
    [ $down -eq 0 ] && echo "$(date -u +%T) reader not answering ssh (rebooting?)"
    down=1; sleep 15; continue
  fi
  down=0
  boot=$(printf '%s\n' "$out" | sed -n 's/^BOOT \([^ ]*\).*/\1/p')
  if [ "$boot" != "$last_boot" ]; then
    echo "$(date -u +%T) boot $boot ($(printf '%s\n' "$out" | sed -n 's/^BOOT [^ ]* //p'))"
    last_boot=$boot
  fi
  printf '%s\n' "$out" | grep -v '^BOOT ' | while IFS= read -r l; do
    key="$boot $l"
    grep -qxF "$key" "$SEEN" || { printf '%s\n' "$key" >> "$SEEN"; echo "  $l"; }
  done
  sleep 20
done
