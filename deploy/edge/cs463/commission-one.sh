#!/usr/bin/env bash
# Run every commission.sh step for one factory-fresh reader, in order.
# Runs on the operator machine. Stops at the first step that exits with an
# error, and pauses for the three things a person has to do: plug in, antenna,
# tag. `health` and `poweroff` report what they found without failing, so read
# their last lines: no reads, or "NOT powering off", does not stop this script.
#
#   ./commission-one.sh <reader-key> <place> <location-key> "<Location name>"
#   ./commission-one.sh cs463-aabbcc dock-door-3 dock "Dock"
#
# Resume after a failure from a given step:
#   FROM=install ./commission-one.sh cs463-aabbcc dock-door-3 dock "Dock"
set -euo pipefail

[ $# -eq 4 ] || { sed -n '2,12p' "$0"; exit 1; }
# lower case, as the SSH alias that commission.sh writes
R=${1,,} P=$2 LOC=$3 LOCNAME=$4
FROM=${FROM:-first}
cd "$(dirname "$0")"
FACTORY_IP=${FACTORY_IP:-192.168.25.160}   # from the environment only; commission.env is not read here

STEPS=(first link setup register cloudserver heartbeat seed install recover ready release health rpc poweroff)
[[ $FROM != *" "* && " ${STEPS[*]} " == *" $FROM "* ]] || { echo "FROM must be one of: ${STEPS[*]}"; exit 1; }

pause() { read -rp ">>> $1 Press Enter to continue (Ctrl-C to stop). " || { echo; echo "stopped: no answer"; exit 1; }; }

run() {
  echo; echo "=== $(date +%H:%M:%S)  $* ==="
  ./commission.sh "$@"
}

started=0
for step in "${STEPS[@]}"; do
  [ "$step" = "$FROM" ] && started=1
  [ $started -eq 1 ] || continue

  case $step in
    first)
      sudo -v
      pause "Plug in ONLY this one factory-fresh reader ($R)."
      echo "Waiting for the reader's app at $FACTORY_IP (boot takes about 2 minutes)..."
      # Ping answers before the vendor app does; `first` fails with "model: not
      # reported" if run in that gap. Wait for the app to name its model (factory
      # login). After 60 tries (5 to 15 minutes) go on anyway: a reader that already has its
      # own password or address never answers here, and `first` says what is wrong.
      for _ in $(seq 60); do
        st=$(curl -s --connect-timeout 3 -m 10 "http://$FACTORY_IP/API?command=getReaderStatus&username=root&password=csl") || true
        grep -q '<Model ' <<<"$st" && break
        sleep 5
      done
      sudo -v
      run first "$R" ;;
    register)   run register "$R" "$P" "$LOC" "$LOCNAME" ;;
    cloudserver|ready|release|rpc)
      [ "$step" = release ] && echo "(release prints nothing for about 3 minutes. It is not hung.)"
      run "$step" "$R" "$P" ;;
    seed)
      run seed "$R"
      echo "Waiting for the reader to accept SSH again..."
      tries=0
      until ssh -o ConnectTimeout=5 "$R" true 2>/dev/null; do
        tries=$((tries + 1))
        if [ $tries -ge 60 ]; then   # 5 to 10 minutes
          echo "$R did not accept SSH in 60 tries. When it does, resume with: FROM=install ./commission-one.sh $R $P $LOC \"$LOCNAME\""
          exit 1
        fi
        sleep 5
      done ;;
    install)
      pause "Connect an antenna to ANT 1."
      run install "$R" ;;
    health)
      pause "Put a tag in front of the antenna."
      run health "$R" "$P" ;;
    poweroff)
      pause "About to power the reader off (it transmits until then)."
      run poweroff "$R" ;;
    *)          run "$step" "$R" ;;
  esac
done

echo; echo "DONE: $R at $P. Check the health and poweroff lines above."
