#!/usr/bin/env bash
# check-static.sh <binary> fails unless the binary links nothing dynamically:
# the proof that the worker's linux build carries none of the desk's cgo
# (hotkey, playback), which stays behind
# `darwin && cgo` build tags. ldd where it exists, which is the worker and the
# release's linux runner; `file` elsewhere, so a Mac's `mise run check` proves
# the same of the same cross-compiled bytes.
set -euo pipefail

binary=${1:?usage: check-static.sh <binary>}
if command -v ldd >/dev/null 2>&1 && ldd "$binary" >/dev/null 2>&1; then
  echo "check-static: $binary links dynamically:" >&2
  ldd "$binary" >&2
  exit 1
fi
if ! command -v ldd >/dev/null 2>&1; then
  if ! file "$binary" | grep -q "statically linked"; then
    echo "check-static: $binary is not statically linked: $(file "$binary")" >&2
    exit 1
  fi
fi
echo "check-static: $binary links nothing dynamically"
