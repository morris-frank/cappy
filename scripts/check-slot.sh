#!/usr/bin/env bash
# check-slot.sh <command...> runs the command once it holds one of this
# machine's check slots, MARIO_CHECK_SLOTS of them (4 by default). A wave of
# eight lanes checking at once ran the load past 50 on ten cores (2026-10-04),
# timing golangci-lint out with 0 issues: a check waiting its turn is faster
# than eight thrashing. Four, the operator's choice, because a check's longest
# step, the race tests, is latency-bound on its slowest package (~2 cores busy on
# average, measured 2026-10-05), so four share ten cores without thrashing;
# capping each one's GOMAXPROCS would only lengthen that tail.
# A test run outside check, a lane's or the integrator's, takes a slot too:
# on 2026-10-14 reruns beside four checks took the load to 50 again, and one
# package's race tests to their ten-minute timeout. Never nest it in check.
# A slot is a directory, since macOS ships no flock; one whose holder is dead
# is taken back.
set -euo pipefail

slots=${MARIO_CHECK_SLOTS:-4}
root="${TMPDIR:-/tmp}/mario-check-slots"
mkdir -p "$root"

held=""
release() { if [ -n "$held" ]; then rm -rf "$held"; fi; }
trap release EXIT
trap 'exit 130' INT TERM

said=""
while [ -z "$held" ]; do
  i=1
  while [ "$i" -le "$slots" ]; do
    slot="$root/$i"
    if mkdir "$slot" 2>/dev/null; then
      echo $$ >"$slot/pid"
      held=$slot
      break
    fi
    pid=$(cat "$slot/pid" 2>/dev/null || true)
    if [ -n "$pid" ] && ! kill -0 "$pid" 2>/dev/null; then
      rm -rf "$slot"
      continue
    fi
    i=$((i + 1))
  done
  if [ -z "$held" ]; then
    if [ -z "$said" ]; then
      echo "check-slot: all $slots check slots are busy; waiting for one" >&2
      said=1
    fi
    sleep 2
  fi
done

"$@"
