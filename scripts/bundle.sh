#!/usr/bin/env bash
# bundle.sh wraps a darwin cappy in Cappy.app and signs it with the hardened
# runtime:
#
#   bash scripts/bundle.sh <cappy binary> <output directory>
#
# It signs as CODESIGN_IDENTITY, in CODESIGN_KEYCHAIN when one is named, and
# ad hoc when no identity is given. Ad hoc is still a bundle signature, binding
# Info.plist, so the notification centre works; what
# it lacks is a team, so Gatekeeper refuses a downloaded copy and every TCC
# grant is keyed to this build's hash and lost at the next upgrade.
#
# Resources holds the mascot as AppIcon.icns, which Finder and the
# notification centre draw: the signature seals it, and `cappy upgrade`
# replaces the bundle whole (upgrade_app.go's installApp), so no release
# breaks the seal. The icns is the vault's brand/icon/cappy-on-obsidian-1024.svg
# rendered by rsvg-convert at each iconset size and packed by iconutil.
set -euo pipefail

if [[ $# -ne 2 ]]; then
  echo "usage: bundle.sh <cappy binary> <output directory>" >&2
  exit 2
fi
binary=$1
out=$2
root=$(cd "$(dirname "$0")/.." && pwd)
app="$out/Cappy.app"

rm -rf "$app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
cp "$root/cmd/cappy/bundle/Info.plist" "$app/Contents/Info.plist"
cp "$root/cmd/cappy/bundle/AppIcon.icns" "$app/Contents/Resources/AppIcon.icns"
cp "$binary" "$app/Contents/MacOS/cappy"
chmod 755 "$app/Contents/MacOS/cappy"

identity=${CODESIGN_IDENTITY:--}
keychain=()
if [[ -n ${CODESIGN_KEYCHAIN:-} ]]; then keychain=(--keychain "$CODESIGN_KEYCHAIN"); fi
# A timestamp is Apple's server, which an ad hoc signature cannot use and
# notarisation requires.
timestamp=--timestamp
if [[ $identity == - ]]; then timestamp=--timestamp=none; fi

codesign --force --options runtime "$timestamp" \
  ${keychain[@]+"${keychain[@]}"} --sign "$identity" "$app"
codesign --verify --strict --verbose=2 "$app"
echo "$app"
