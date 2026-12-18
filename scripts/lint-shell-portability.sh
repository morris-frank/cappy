#!/usr/bin/env bash
# lint-shell-portability.sh refuses bash 4 features in shell that has to run on
# a workstation.
#
# macOS ships bash 3.2 — frozen in 2007, when bash moved to GPLv3 — and it is
# what `#!/usr/bin/env bash` finds there unless somebody has installed another
# one and put it first on PATH. So the oldest bash this repository's scripts can
# meet is 3.2, and shellcheck will not say so: it checks dialect, not version.
#
# This is not hypothetical and not once. `mise run install` shipped broken to the
# workstation for a day with `declare -A` in scripts/link-tools.sh — the script
# whose whole job is putting tools on PATH — and the failure read as
# `declare: -A: invalid option`, which names the symptom and not the cause. The
# same construct went into a data-copy script the day after. Two for two
# is a class, so it gets a rule rather than a third round of remembering.
#
# What is banned, and what to write instead:
#
#   declare -A / local -A   two indexed arrays and a scan, or a temp file
#   mapfile / readarray     while IFS= read -r line; do … done < file
#   ${var^^} ${var,,}       tr '[:lower:]' '[:upper:]'
#   [[ -v name ]]           [[ -n ${name:-} ]]
#   &>>                     >>file 2>&1
#
# Empty arrays are the other half of the same trap and cannot be grepped for:
# under `set -u`, bash 3.2 errors on expanding one, and empty is usually the
# happy path. Both scripts here keep their problem list in a file for that
# reason, and it is worth copying.
set -euo pipefail

cd -- "$(cd -- "$(dirname -- "${BASH_SOURCE[0]:-$0}")/.." && pwd -P)"

# One pattern per line: a POSIX ERE, then a tab, then what to write instead.
findings=$(mktemp)
trap 'rm -f -- "$findings"' EXIT

scan() {
  local pattern=$1 instead=$2
  # Tracked shell only, and never this file — it names every construct it bans.
  #
  # `|| true` because git grep exits 1 on no matches, which is the answer this
  # script wants most of the time and `set -e` would otherwise read as failure.
  local hits
  hits=$(git grep -nE -- "$pattern" -- '*.sh' ':!scripts/lint-shell-portability.sh' || true)
  [[ -n $hits ]] || return 0

  while IFS= read -r hit; do
    # git grep prints path:line:content. A construct named in a comment is prose
    # about the rule — every script that obeys it explains why — so only code
    # counts.
    local code=${hit#*:}
    code=${code#*:}
    case $code in
    ' '*'#'* | '#'*) continue ;;
    esac
    [[ $code =~ ^[[:space:]]*# ]] && continue

    printf '%s\n    bash 4 only; use %s\n' "$hit" "$instead" >> "$findings"
  done <<< "$hits"
}

scan '(declare|local|typeset) +-[a-zA-Z]*A' 'two indexed arrays and a scan, or a temp file'
scan '\b(mapfile|readarray)\b'              'while IFS= read -r line; do … done'
scan '\$\{[A-Za-z_][A-Za-z0-9_]*(\[[^]]*\])?(\^\^|,,)' "tr '[:lower:]' '[:upper:]'"
scan '\[\[ +-v +'                           '[[ -n ${name:-} ]]'
scan '&>>'                                  '>>file 2>&1'

if [[ -s $findings ]]; then
  printf 'lint-shell-portability: bash 4 constructs in shell that runs on macOS\n\n' >&2
  cat -- "$findings" >&2
  printf '\nmacOS ships bash 3.2. See the header of %s.\n' "${BASH_SOURCE[0]}" >&2
  exit 1
fi

printf 'lint-shell-portability: no bash 4 constructs in tracked shell\n'
