#!/bin/sh
# shellcheck disable=SC2016,SC2086  # the single-quoted scripts run on the reader; `set -- $r` splits on purpose
# Clean-reboot a reader repeatedly for MINUTES (default 30); classify each boot by the vendor app:
# healthy = /API answers with a body; wedged = empty /API body + lookupFromJars NPEs after this boot's
# "Context Initialized". Never pulls power; touches nothing but `systemctl reboot`.
# STOP_ON=wedged (or healthy) ends the cycle at the first boot with that verdict, leaving the reader in it.
# usage: [STOP_ON=wedged] reboot_cycle.sh <reader> [minutes]     <reader> = its key, which is also its SSH alias
H=${1:?usage: reboot_cycle.sh <reader> [minutes]}; MIN=${2:-30}; END=$(( $(date +%s) + MIN*60 )); n=0; ok=0; bad=0
probe() { timeout 20 ssh -o BatchMode=yes -o ConnectTimeout=6 "$H" "PRE=$1"'; L=/opt/EmbeddedGlassFish/logs/CS463System.log; c=$(wc -l < $L); [ "$c" -lt "$PRE" ] && PRE=0
 ci=$(tail -n +$((PRE+1)) $L | grep -n "Context Initialized" | tail -1 | cut -d: -f1)
 if [ -z "$ci" ]; then echo "wait $(cut -d. -f1 /proc/uptime)"; exit; fi
 npe=$(tail -n +$((PRE+ci)) $L | grep -c lookupFromJars); b=$(curl -s --max-time 8 "http://localhost/API?command=bogus" | wc -c)
 echo "ready $(cut -d. -f1 /proc/uptime) $npe $b $(netstat -tn | grep -c ":8883 .*ESTABLISHED")"' 2>/dev/null; }
while [ $(( $(date +%s) + 300 )) -lt $END ]; do
  n=$((n+1)); PRE=$(timeout 15 ssh -o BatchMode=yes "$H" 'wc -l < /opt/EmbeddedGlassFish/logs/CS463System.log')
  ssh -o BatchMode=yes "$H" 'sync; (sleep 1; systemctl reboot) >/dev/null 2>&1 &'; sleep 30
  verdict=timeout
  for _ in $(seq 1 50); do
    r=$(probe "$PRE"); set -- $r
    if [ "${1:-}" = ready ] && [ "${2:-0}" -ge 0 ]; then
      sleep 30; r=$(probe "$PRE"); set -- $r
      if [ "${4:-0}" -gt 0 ]; then verdict=healthy; ok=$((ok+1)); else verdict=wedged; bad=$((bad+1)); fi
      echo "$(date -u +%T) boot $n: $verdict (up ${2}s, NPEs this boot ${3}, API bytes ${4}, broker conns ${5})"; break
    fi
    sleep 10
  done
  [ "$verdict" = "${STOP_ON:-none}" ] && { echo "$(date -u +%T) STOP_ON=$STOP_ON reached: leaving it $verdict"; break; }
  [ "$verdict" = timeout ] && { echo "$(date -u +%T) boot $n: no Context Initialized within ~9 min"; bad=$((bad+1)); }
done
echo "$(date -u +%T) DONE: $n boots, $ok healthy, $bad wedged/timeout"
