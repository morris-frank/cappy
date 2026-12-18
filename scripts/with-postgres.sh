#!/usr/bin/env bash
# with-postgres.sh <command...> runs the command beside a Postgres of its own,
# named to it by $CAPPY_POSTGRES_TEST_URL, and stops it after: check's
# meeting-projection tests (internal/meeting/adapter/pgprojection) run
# through it.
#
# Starting a process is the gap: what those tests prove is Postgres's own
# transactions, locks and arrays, which no double stands in for and no pure-Go
# library embeds, so the binaries mise.toml pins (the major example-data runs)
# are run here. One throwaway cluster per check, on a free loopback port with
# its socket in its own directory, so parallel worktrees' checks never share
# one. An absent binary is a failure, exit 4, never a skip.
set -euo pipefail

for bin in initdb pg_ctl; do
  if ! command -v "$bin" >/dev/null 2>&1; then
    echo "with-postgres: no $bin on PATH; mise install puts mise.toml's there" >&2
    exit 4
  fi
done

dir=$(mktemp -d "${TMPDIR:-/tmp}/mario-postgres.XXXXXX")
started=""
stop() {
  if [ -n "$started" ]; then
    pg_ctl -D "$dir/data" -m immediate stop >/dev/null 2>&1 || true
  fi
  rm -rf -- "$dir"
}
trap stop EXIT
trap 'exit 130' INT TERM

if ! initdb -D "$dir/data" -U mario --auth=trust --no-sync >"$dir/initdb.log" 2>&1; then
  echo "with-postgres: initdb failed:" >&2
  tail -n 20 "$dir/initdb.log" >&2
  exit 4
fi

tries=0
port=""
while [ -z "$started" ]; do
  tries=$((tries + 1))
  if [ "$tries" -gt 5 ]; then
    echo "with-postgres: no cluster came up in 5 tries; its last log:" >&2
    tail -n 20 "$dir/log" >&2 || true
    exit 4
  fi
  port=$((20000 + RANDOM % 40000))
  if pg_ctl -D "$dir/data" -l "$dir/log" -w -t 30 \
    -o "-p $port -k $dir -c listen_addresses=127.0.0.1 -c fsync=off -c max_connections=200" start >/dev/null 2>&1; then
    started=1
  fi
done

CAPPY_POSTGRES_TEST_URL="host=127.0.0.1 port=$port user=mario dbname=postgres sslmode=disable" "$@"
