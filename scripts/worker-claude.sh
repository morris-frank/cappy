#!/usr/bin/env bash
# worker-claude.sh is `mise run claude-profiles`: the worker VM's shared Claude
# logins, the MARIO_CLAUDE_CONFIG_DIRS profiles every run with no owner spends
# (a person's own runs spend only their stored token). Over the IAP tunnel, as
# the operator's own gcloud login, like deploy.sh:
#
#   list           each profile and what `cappy-worker account show` measures it at,
#                  then, at a terminal, offers to log each dead one in again
#   add <name>     log a new profile in (interactive), then append it
#   login <name>   log an existing profile in again: another account, or a dead login
#   remove <name>  drop it from the list and delete its directory, login and all
#
# A profile is ~/.claude-profiles/<name> on the VM: its .claude.json names the
# account, and its .oauth-token, from `claude setup-token`, is the year-long
# sign-in every launch under it spends (adapter.ProfileTokenFile). The list
# is worker.env's one MARIO_CLAUDE_CONFIG_DIRS line, rewritten whole and never
# appended twice, because worker.env survives every deploy and deploy.env does
# not carry it.
# It runs in the worker's cappy-worker container, as the deployment's Terraform core/worker
# runs it, whose $HOME holds both. A change restarts that container, which
# reads the env at its start alone.
#
#   MARIO_WORKER_INSTANCE, MARIO_WORKER_ZONE, RELEASE_GCP_PROJECT  as deploy.sh's
set -euo pipefail

for name in MARIO_WORKER_INSTANCE MARIO_WORKER_ZONE RELEASE_GCP_PROJECT; do
  if [[ -z ${!name:-} ]]; then
    echo "worker-claude: $name is unset; scripts/deploy.sh's header says what it names" >&2
    exit 4
  fi
done

verb=${1:-list}
profile=${2:-}
case $verb in
  list) ;;
  add | login | remove)
    if [[ ! $profile =~ ^[A-Za-z0-9][A-Za-z0-9._@-]*$ ]]; then
      echo "worker-claude: $verb takes a profile name of letters, digits and ._@-" >&2
      exit 2
    fi
    ;;
  *)
    echo "usage: mise run claude-profiles [list | add <name> | login <name> | remove <name>]" >&2
    exit 2
    ;;
esac

# Run in the worker's cappy-worker container by bash -c with the verb and name as
# its arguments; it exits 10 when it changed worker.env, for the restart.
# shellcheck disable=SC2016 # expanded on the worker, not here
remote='
set -eu
verb=$1 profile=$2
env=$HOME/.config/cappy/worker.env
[ -e "$env" ] || env=$HOME/.config/mario/worker.env
base=$HOME/.claude-profiles
dirs=$(sed -n -E "s/^(MARIO|CAPPY)_CLAUDE_CONFIG_DIRS=//p" "$env" 2>/dev/null | tail -n 1)
# The line keeps the name the file already uses: CAPPY_ once terraform writes it.
key=MARIO_CLAUDE_CONFIG_DIRS
! grep -q "^CAPPY_" "$env" 2>/dev/null || key=CAPPY_CLAUDE_CONFIG_DIRS
dir=$base/$profile
listed() { case ":$dirs:" in *":$dir:"*) return 0 ;; esac; return 1; }
store() {
  tmp=$(mktemp "$env.XXXXXX")
  grep -v -E "^(MARIO|CAPPY)_CLAUDE_CONFIG_DIRS=" "$env" >"$tmp" 2>/dev/null || :
  [ -z "$1" ] || echo "$key=$1" >>"$tmp"
  chmod 600 "$tmp" && mv "$tmp" "$env"
  echo "worker-claude: $key=${1:-(none)}"
  stored=10
}
stored=0
login() {
  mkdir -p "$dir" && chmod 700 "$base" "$dir"
  was=$(sed -n "s/.*\"emailAddress\": *\"\([^\"]*\)\".*/\1/p" "$dir/.claude.json" 2>/dev/null | head -n 1)
  yes=n
  if [ -n "$was" ]; then
    printf "worker-claude: %s is %s; keep that account? [Y/n] " "$profile" "$was"
    read -r yes || yes=
  fi
  if [ "$yes" = n ] || [ "$yes" = N ]; then
    echo "worker-claude: in the claude that opens, run /login as the account $profile pays with, then /exit"
    CLAUDE_CONFIG_DIR=$dir claude
    grep -q emailAddress "$dir/.claude.json" 2>/dev/null || { echo "worker-claude: $dir states no account; nothing changed" >&2; exit 1; }
  fi
  echo "worker-claude: sign in as the account $profile pays with; setup-token prints a year-long token"
  CLAUDE_CONFIG_DIR=$dir claude setup-token
  printf "worker-claude: paste the token (not echoed): "
  stty -echo; read -r token || token=; stty echo; echo
  case $token in sk-ant-oat01-?*) ;; *) echo "worker-claude: that is no sk-ant-oat01- token; nothing changed" >&2; exit 1 ;; esac
  (umask 077 && printf "%s\n" "$token" >"$dir/.oauth-token.tmp") && mv "$dir/.oauth-token.tmp" "$dir/.oauth-token"
  # The token supersedes the login that expires, which would otherwise be refreshed.
  rm -f "$dir/.credentials.json"
}
case $verb in
  list)
    # An image from before vN carries the worker under its old name only.
    out=$("$(command -v cappy-worker || echo rosalina)" account show --no-glyphs 2>&1 | sed -n "/^rotation/,/^burn/p" | sed "\$d")
    printf "%s\n" "$out"
    [ -t 0 ] || exit 0
    # A row is its name, then indented lines; a dead one says to log in again.
    dead=$(printf "%s\n" "$out" | awk "/^[^ ]/ {n=\$1} /^ / && /log in again|no token|no login stored|HTTP 401/ {print n}" | sort -u)
    relogged=
    for p in $dead; do
      profile=$p dir=$base/$p
      listed || continue
      printf "worker-claude: log %s in again? [y/N] " "$p"
      read -r yes || yes=
      case $yes in y | Y) login && relogged=1 ;; esac
    done
    [ -z "$relogged" ] || store "$dirs"
    ;;
  add)
    if listed; then echo "worker-claude: $profile is listed already; login replaces its login" >&2; exit 5; fi
    login
    store "${dirs:+$dirs:}$dir"
    ;;
  login)
    listed || { echo "worker-claude: $profile is not listed; add it" >&2; exit 2; }
    login
    store "$dirs"
    ;;
  remove)
    listed || { echo "worker-claude: $profile is not listed" >&2; exit 2; }
    kept=$(printf %s "$dirs" | tr ":" "\n" | grep -vxF "$dir" | paste -sd: - || :)
    store "$kept"
    rm -rf "$dir"
    echo "worker-claude: deleted $dir"
    ;;
esac
exit $stored
'

# shellcheck disable=SC2016 # expanded on the worker, not here
printf -v command 't=; [ -t 0 ] && t=-t; c=rosalina; ! sudo docker inspect worker >/dev/null 2>&1 || c=worker; sudo docker exec -i $t $c bash -c %q _ %q %q; rc=$?; [ $rc -ne 10 ] || { sudo systemctl restart $c && echo "worker-claude: restarted cappy-worker"; rc=$?; }; exit $rc' "$remote" "$verb" "$profile"
gcloud compute ssh "$MARIO_WORKER_INSTANCE" --project "$RELEASE_GCP_PROJECT" \
  --zone "$MARIO_WORKER_ZONE" --tunnel-through-iap --command "$command" -- -t
