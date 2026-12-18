#!/usr/bin/env bash
# install-local.sh is `mise run deploy --local`: this checkout's cappy, built as
# release.yml builds its darwin assets, swapped in over /Applications/Cappy.app
# — the bundle `cappy upgrade` and ~/bin/cappy use — and the launchd agent
# running it restarted, so a developer runs their own build without waiting
# for a release. cappy-corpus, which no release carries, goes to ~/bin, built as
# deploy/job's image builds it. No cappy-worker: a Mac runs none (the operator's
# 2026-10-31 decision, cmd/cappy's newSetupCmd).
#
# Cappy.app is signed as CODESIGN_IDENTITY (a Developer ID Application identity
# in the login keychain, set in mise.local.toml), else ad hoc, whose every swap
# loses the TCC grants (scripts/bundle.sh's header).
set -euo pipefail

if [[ $(uname -s)/$(uname -m) != Darwin/arm64 ]]; then
  echo "install-local: darwin/arm64 only; this is $(uname -s)/$(uname -m)" >&2
  exit 2
fi

root=$(git rev-parse --show-toplevel)
cd -- "$root"
version=$(git describe --tags --always --dirty)
version=${version#v}
out=dist/install-local
rm -rf "$out"
mkdir -p "$out"

# release.yml's stamped values, read from the same Actions variables.
stamp() {
  local value
  value=$(gh variable get "$1") && [[ -n $value ]] || {
    echo "install-local: the Actions variable $1 is empty or unreadable: nothing to stamp" >&2
    exit 4
  }
  printf '%s' "$value"
}
tenant=$(stamp ENTRA_TENANT)
audience=$(stamp ENTRA_AUDIENCE)
worker=$(stamp HOSTED_WORKER_URL)
corpus=$(stamp HOSTED_CORPUS_URL)

# release.yml's "Build cappy" step.
CGO_ENABLED=1 CGO_CFLAGS="-O2 -g -mmacosx-version-min=13.0" CGO_LDFLAGS="-mmacosx-version-min=13.0" \
  go build -trimpath \
  -ldflags "-s -w -X main.version=$version -X main.defaultEntraTenant=$tenant -X main.defaultEntraAudience=$audience -X main.hostedWorker=$worker -X main.hostedCorpus=$corpus" \
  -o "$out/cappy" ./cmd/cappy
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$out/cappy-corpus" ./cmd/cappy-corpus

if [[ -z ${CODESIGN_IDENTITY:-} ]]; then
  echo "install-local: no CODESIGN_IDENTITY, signing ad hoc: macOS forgets Cappy's permission grants on every swap" >&2
fi
bash scripts/bundle.sh "$out/cappy" "$out" >/dev/null

# cappy-corpus runs no daemon here, so a rename is the whole swap.
mkdir -p "$HOME/bin"
cp "$out/cappy-corpus" "$HOME/bin/.cappy-corpus.new"
mv "$HOME/bin/.cappy-corpus.new" "$HOME/bin/cappy-corpus"
echo "installed cappy-corpus $version at $HOME/bin/cappy-corpus"

# Cappy.app staged beside the live one and swapped by two renames, the old one
# put back if the second fails, so there is never no app.
# /Applications, not ~/Applications: deskBinary prefers ~/Applications, so a
# dev build there shadows the release bundle the desk upgrades daily, and the
# desk stays on a dev build that never upgrades itself (2026-12-12).
apps=/Applications
mkdir -p "$apps"
stage=$(mktemp -d "$apps/.Cappy.install.XXXXXX")
trap 'rm -rf "$stage"' EXIT
ditto "$out/Cappy.app" "$stage/Cappy.app"
if [[ -e $apps/Cappy.app ]]; then mv "$apps/Cappy.app" "$stage/Cappy.app.prev"; fi
if ! mv "$stage/Cappy.app" "$apps/Cappy.app"; then
  if [[ -e $stage/Cappy.app.prev ]]; then mv "$stage/Cappy.app.prev" "$apps/Cappy.app"; fi
  echo "install-local: could not move Cappy.app into $apps; the previous one is back" >&2
  exit 1
fi
echo "installed Cappy.app $version at $apps/Cappy.app"

# Each binary's zsh completion, ~/.zfunc/_<binary>, from the bytes just installed.
"$out/cappy" completion zsh install
"$out/cappy-corpus" completion zsh install

if launchctl print "gui/$UID/mario.cappy" >/dev/null 2>&1; then
  launchctl kickstart -k "gui/$UID/mario.cappy"
  echo "restarted mario.cappy"
else
  echo "mario.cappy is not installed; nothing restarted"
fi
