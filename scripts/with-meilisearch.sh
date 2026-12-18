#!/usr/bin/env bash
# with-meilisearch.sh <command...> runs the command beside a Meilisearch of its
# own, named to it by $CAPPY_MEILISEARCH_CANARY_URL and _KEY, and kills it
# after: check's corpus canary
# (internal/search/adapter/meilisearch/canary_test.go) reads through it.
#
# Starting a process is the gap: what the canary proves is Meilisearch's own
# filtering, ranking and derivation of words, which no double can stand in for
# and no Go library embeds, so the binary mise.toml pins is run here. One
# instance per check, on a free loopback port, with a throwaway data dir and
# master key, so the parallel worktrees' checks (scripts/check-slot.sh) never
# share one. An absent binary is a failure, exit 4, never a skip: a canary
# check cannot run is a canary nobody heard.
set -euo pipefail

if ! command -v meilisearch >/dev/null 2>&1; then
  echo "with-meilisearch: no meilisearch on PATH; mise install puts mise.toml's there" >&2
  exit 4
fi
if ! command -v curl >/dev/null 2>&1; then
  echo "with-meilisearch: no curl on PATH to see the instance answer" >&2
  exit 4
fi

dir=$(mktemp -d "${TMPDIR:-/tmp}/mario-meilisearch.XXXXXX")
pid=""
stop() {
  if [ -n "$pid" ]; then
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
  fi
  rm -rf -- "$dir"
}
trap stop EXIT
trap 'exit 130' INT TERM

key=$(od -An -N24 -tx1 /dev/urandom | tr -d ' \n')

# A port is free once this instance holds it: one another process took first
# makes the start fail, and another port is tried. /version answers only this
# instance's key, so a stranger on the port is never mistaken for it.
tries=0
url=""
while [ -z "$url" ]; do
  tries=$((tries + 1))
  if [ "$tries" -gt 5 ]; then
    echo "with-meilisearch: no instance came up in 5 tries; its last log:" >&2
    tail -n 20 "$dir/log" >&2 || true
    exit 4
  fi
  port=$((20000 + RANDOM % 40000))
  rm -rf -- "$dir/data"
  meilisearch --db-path "$dir/data" --dump-dir "$dir/dumps" --snapshot-dir "$dir/snapshots" \
    --http-addr "127.0.0.1:$port" --master-key "$key" --env development \
    --no-analytics --max-indexing-threads 2 --log-level WARN >"$dir/log" 2>&1 &
  pid=$!
  waited=0
  while kill -0 "$pid" 2>/dev/null && [ "$waited" -lt 300 ]; do
    if curl -fsS -o /dev/null -H "Authorization: Bearer $key" "http://127.0.0.1:$port/version" 2>/dev/null; then
      url="http://127.0.0.1:$port"
      break
    fi
    sleep 0.1
    waited=$((waited + 1))
  done
  if [ -z "$url" ]; then
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
    pid=""
  fi
done

CAPPY_MEILISEARCH_CANARY_URL=$url CAPPY_MEILISEARCH_CANARY_KEY=$key "$@"
