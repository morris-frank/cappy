#!/usr/bin/env bash
# lint-boundaries.sh proves that .golangci.yml's depguard rules — the
# machine-enforced form of AGENTS.md's dependency law — actually fire.
#
# It asserts five things:
#
#   1. The real tree passes. A rule that only ever fails is useless.
#   2. Every deliberate violation in a boundaryfixture package is reported, by
#      the rule that is supposed to report it, and no import a carve-out
#      allows — the shared kernel — is.
#   3. Every context in the tree is named by the rules that enumerate contexts.
#   4. Every tenant connector is denied to every binary but cmd/cappy-corpus by
#      `no-tenant-connectors` — the direction that earns that binary its
#      existence.
#   5. Every `pkg` in the config that names something in this module is still a
#      prefix of a package that exists.
#
# What each binary may *link* is not asked here. It was — three `*-only`
# mirrors, a platform-restricted list and six coverage loops — and depguard
# could only ever answer it about a cmd/ file's direct imports, while a binary
# links its imports' imports too. TestBinaryLinks (binary_links_test.go) asks
# `go list -deps` instead, and an allowlist there needs no coverage derivation.
#
# (2) is the part that matters. The repository shipped a depguard `files` glob
# that matched zero files for its entire life (finding D-01): lint was green,
# the rule was a no-op, and nothing could tell the difference. A boundary rule
# without a fixture proving it can fail is indistinguishable from no rule.
#
# (4) is the one that holds a boundary somebody could undo by accident, and it
# is the last of its kind: `no-speech-vendors` was its twin until cmd/noteblock
# folded back into cmd/cappy-worker, at which point a negation over every binary but
# one had no binary left to except. It is asserted as a named list rather than a
# context sweep: the eight connectors are the whole of what MARIO_MSGRAPH_*,
# MARIO_HUBSPOT_TOKEN, MARIO_SLACK_TOKEN, MARIO_ZOTERO_API_KEY,
# MARIO_JAMIE_API_KEY and MARIO_NCBI_API_KEY are reachable through, so a rule
# that had lost one of them would leave the everyday binary able to read a
# tenant inbox with nothing saying so.
#
# (3) is the part that keeps (2) honest as the tree grows. depguard matches a
# `deny` entry's `pkg` by prefix and nothing else — a `*`, `?` or `{a,b}` in it
# matches nothing at all and reports nothing (verified against golangci-lint
# 2.12.2), so "any context's adapter" cannot be written as one pattern and the
# rules that need it are enumerations. An enumeration silently omits the
# context nobody remembered to add, which is D-01 wearing a different hat. So
# the context list is derived from the directory tree here and checked against
# the config, and a new context fails this script until the rules name it.
#
# (5) is the same defect read backwards, and it is the one the tree grows on its
# own: a `pkg` that named a package somebody has since renamed or deleted is a
# prefix of nothing, matches nothing, reports nothing, and stays green forever.
# (3) cannot see it — it asks whether each context is covered, and a stale entry
# is an entry too many rather than one too few — and (2) only sees the handful of
# prefixes EXPECTED happens to name.
#
# The fixtures' violations sit behind the `lintfixture` build tag, so ordinary
# build/vet/test/lint runs never see them; this script is the only thing that
# lints with that tag set.

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

MODULE="github.com/morris-frank/cappy"
CONFIG=".golangci.yml"

# Each entry is "<rule>|<denied import>": the depguard rule that must fire, and
# the import it must fire on. Keep in step with the fixture packages.
#
# depguard reports only the *first* rule that matches a given import, so each
# expectation below names an import exactly one rule can claim. That is why the
# same package appears under different rules from different fixture directories
# rather than twice from one.
EXPECTED=(
    "domain|github.com/morris-frank/cappy/internal/platform/banner"
    "domain|github.com/morris-frank/cappy/internal/gen/contract/runenvelope"
    "domain|charm.land/lipgloss/v2"
    "domain|net/http"
    "domain|os"
    "domain|os/exec"
    "kernel|os"
    "kernel|github.com/morris-frank/cappy/internal/platform/banner"
    "app|github.com/morris-frank/cappy/internal/runlog/adapter/runstore"
    "app|charm.land/lipgloss/v2"
    "app|github.com/morris-frank/cappy/internal/gen/contract/runenvelope"
    "foreign-agentrun-internals|github.com/morris-frank/cappy/internal/agentrun/domain"
    "foreign-automation-internals|github.com/morris-frank/cappy/internal/automation/adapter/cloudrun"
    "foreign-launchpad-internals|github.com/morris-frank/cappy/internal/launchpad/adapter/focus"
    "foreign-linear-internals|github.com/morris-frank/cappy/internal/linear/adapter/graphql"
    "foreign-llm-internals|github.com/morris-frank/cappy/internal/llm/adapter/openrouter"
    "foreign-meeting-internals|github.com/morris-frank/cappy/internal/meeting/domain"
    "foreign-publish-internals|github.com/morris-frank/cappy/internal/publish/adapter/vault"
    "foreign-search-internals|github.com/morris-frank/cappy/internal/search/domain"
    "foreign-runlog-internals|github.com/morris-frank/cappy/internal/runlog/domain"
    "foreign-runlog-internals|github.com/morris-frank/cappy/internal/runlog/adapter/runstore"
    "foreign-workloop-internals|github.com/morris-frank/cappy/internal/workloop/domain"
    "foreign-workloop-internals|github.com/morris-frank/cappy/internal/workloop/adapter"
    "surface-crosstalk-notification|github.com/morris-frank/cappy/internal/surface/notification/app"
    "surface-crosstalk-corpus|github.com/morris-frank/cappy/internal/surface/corpus/app"
    "surface-crosstalk-api|github.com/morris-frank/cappy/internal/surface/api/app"
    "surface-crosstalk-menubar|github.com/morris-frank/cappy/internal/surface/menubar/app"
    "surface-crosstalk-slack|github.com/morris-frank/cappy/internal/surface/slack/app"
    "slack-websocket|github.com/coder/websocket"
    "no-tenant-connectors|github.com/morris-frank/cappy/internal/intake/adapter/msgraph"
    "no-tenant-connectors|github.com/morris-frank/cappy/internal/intake/adapter/teams"
    "no-tenant-connectors|github.com/morris-frank/cappy/internal/intake/adapter/onedrive"
    "no-tenant-connectors|github.com/morris-frank/cappy/internal/intake/adapter/hubspot"
    "no-tenant-connectors|github.com/morris-frank/cappy/internal/intake/adapter/slack"
    "no-tenant-connectors|github.com/morris-frank/cappy/internal/intake/adapter/zotero"
    "no-tenant-connectors|github.com/morris-frank/cappy/internal/intake/adapter/jamie"
    "no-tenant-connectors|github.com/morris-frank/cappy/internal/intake/adapter/literature"
    "cmd-styles|charm.land/lipgloss/v2"
    "tui|database/sql"
    "platform|github.com/morris-frank/cappy/internal/runlog/app"
)

# The fixture packages, one per rule family. A fixture has to sit where its
# rule's `files` glob looks, which is why several of them live inside the
# context they are about rather than under internal/boundaryfixture.
FIXTURES=(
    ./internal/boundaryfixture/...
    ./internal/platform/boundaryfixture/...
    ./internal/platform/kernel/boundaryfixture/...
    ./internal/surface/boundaryfixture/...
    ./cmd/cappy-worker/boundaryfixture/...
)

# rule_denies <rule> prints the `pkg` value of every deny entry belonging to
# one depguard rule. It reads the block by indentation: rules are keyed at
# eight spaces under `settings.depguard.rules`, and the block ends at the next
# key with that indent. Nothing else in this file is indented that way.
rule_denies() {
    awk -v rule="$1" '
        $0 == "        " rule ":" { inblock = 1; next }
        inblock && /^        [a-z]/ { inblock = 0 }
        inblock && /^ *- pkg: "/ {
            line = $0
            sub(/^ *- pkg: "/, "", line)
            sub(/".*$/, "", line)
            print line
        }
    ' "$CONFIG"
}

# rule_pkgs prints every deny entry in the config as "<rule> <pkg>", reading the
# rule name by the same indentation contract rule_denies uses: a rule is the
# only thing keyed at eight spaces.
rule_pkgs() {
    awk '
        /^        [a-z][a-zA-Z0-9-]*:$/ {
            rule = $0
            sub(/^ */, "", rule)
            sub(/:$/, "", rule)
        }
        /^ *- pkg: "/ {
            line = $0
            sub(/^ *- pkg: "/, "", line)
            sub(/".*$/, "", line)
            print rule, line
        }
    ' "$CONFIG"
}

# contexts prints every bounded context in the tree as a path relative to
# internal/ — a directory holding an `app` or a `domain` package. Nested
# contexts (transform/speak, surface/slack) come out with their full path,
# which is the name the depguard rules use. Fixture packages are not contexts.
contexts() {
    find internal -mindepth 2 -maxdepth 4 -type d \( -name app -o -name domain \) \
        -not -path '*/boundaryfixture/*' \
        | sed 's#^internal/##; s#/[^/]*$##' \
        | sort -u
}

fail() {
    echo "lint-boundaries: FAIL — $*" >&2
    coverage_failed=1
}

echo "lint-boundaries: the tree itself must be clean"
golangci-lint run ./...

echo "lint-boundaries: every context must be named by the rules that enumerate them"
coverage_failed=0

app_denies="$(rule_denies app)"
platform_denies="$(rule_denies platform)"
tenant_denies="$(rule_denies no-tenant-connectors)"

if [[ -z "$app_denies" || -z "$platform_denies" || -z "$tenant_denies" ]]; then
    echo "lint-boundaries: FAIL — could not read the deny lists out of ${CONFIG}." >&2
    echo "  The rule blocks are matched by indentation; if the file was reformatted," >&2
    echo "  fix rule_denies() here rather than dropping the check." >&2
    exit 1
fi

# A deny entry covers an import when it is a prefix of it, because that is how
# depguard itself matches. `internal/transform` covers `transform/speak`; the
# check accepts either, exactly as the linter would.
covered_by() {
    local want="$1" list="$2" pkg
    while read -r pkg; do
        [[ -z "$pkg" ]] && continue
        [[ "$want" == "$pkg" || "$want" == "$pkg"/* ]] && return 0
    done <<<"$list"
    return 1
}

while read -r ctx; do
    [[ -z "$ctx" ]] && continue

    # Every context that has adapters must be in the app rule's deny list, or
    # its own application layer could import them and nothing would say so.
    if [[ -d "internal/${ctx}/adapter" ]]; then
        if ! covered_by "${MODULE}/internal/${ctx}/adapter" "$app_denies"; then
            fail "the 'app' rule does not deny ${MODULE}/internal/${ctx}/adapter."
        fi
    fi

    # Every context must be foreign to somebody: some rule has to exclude the
    # context that owns it and deny reaching into it from everywhere else. A
    # context of an `app` alone (query) has no internals to deny: its app is
    # the API others call, and a rule naming a missing domain or adapter would
    # fail the existence check below.
    if [[ -d "internal/${ctx}/domain" || -d "internal/${ctx}/adapter" ]] &&
        ! grep -qF "\"!**/internal/${ctx}/**\"" "$CONFIG"; then
        fail "no rule in ${CONFIG} excludes '!**/internal/${ctx}/**', so nothing stops another context importing ${ctx}'s internals."
    fi

    # platform sits below every context and must be forbidden to reach any.
    if ! covered_by "${MODULE}/internal/${ctx}" "$platform_denies"; then
        fail "the 'platform' rule does not deny ${MODULE}/internal/${ctx}."
    fi
done <<<"$(contexts)"

# The tenant negation, asserted the same way and for the same reason: these eight
# packages are the whole of what the five tenant credentials and NCBI's key are
# reachable through, and a rule that had lost one of them would report nothing
# and stay green. A ninth connector belongs on this list the day it is written — that is
# the one thing this cannot derive, because "an adapter that holds a tenant
# credential" is not a fact about the directory tree.
for connector in msgraph teams onedrive hubspot slack zotero jamie literature; do
    if ! covered_by "${MODULE}/internal/intake/adapter/${connector}" "$tenant_denies"; then
        fail "the 'no-tenant-connectors' rule does not deny ${MODULE}/internal/intake/adapter/${connector}, so any binary could sweep the tenant with it."
    fi
done

echo "lint-boundaries: every deny prefix must still name a package that exists"

# The packages a deny can possibly match, with the fixture tag set because the
# fixture packages are part of what the rules are asked about. Held in a
# variable rather than an array: bash 3.2 errors on expanding an empty one under
# `set -u`, and this list is read as lines either way.
packages="$(go list -tags lintfixture ./...)"

# The prefix test depguard performs, against the tree rather than against an
# import. It must stay a prefix test: `internal/intake` names no package of its
# own and resolves only because packages sit underneath it, and an equality test
# would report every such entry and invite somebody to "fix" the rules by
# narrowing them.
covers_a_package() {
    local want="$1" pkg
    while IFS= read -r pkg; do
        [[ "$want" == "$pkg" || "$pkg" == "$want"/* ]] && return 0
    done <<<"$packages"
    return 1
}

while read -r rule pkg; do
    [[ -z "$pkg" ]] && continue
    case "$pkg" in
    "$MODULE" | "$MODULE"/*) ;;
    *) continue ;;
    esac
    if ! covers_a_package "$pkg"; then
        fail "the '${rule}' rule denies '${pkg}', which prefixes no package in this module. depguard matches a deny by prefix and only by prefix, so that entry reports nothing and stays green forever. Point it at what the package is called now, or delete it."
    fi
done <<<"$(rule_pkgs)"

if [[ "$coverage_failed" -ne 0 ]]; then
    echo >&2
    echo "  A context arrived without the rules that cover it, or a rule names" >&2
    echo "  something that is no longer there. Fix ${CONFIG};" >&2
    echo "  do not relax this check. An enumeration nobody extends is the same" >&2
    echo "  silent no-op as a glob that matches nothing." >&2
    exit 1
fi

echo "lint-boundaries: the fixtures must be reported"
fixture_output=""
fixture_status=0
fixture_output="$(golangci-lint run --build-tags lintfixture "${FIXTURES[@]}" 2>&1)" || fixture_status=$?

if [[ "$fixture_status" -eq 0 ]]; then
    echo "lint-boundaries: FAIL — linting the boundary fixtures succeeded." >&2
    echo "  The dependency-law rules are not firing. That is exactly the D-01 failure" >&2
    echo "  mode: lint green, rule a no-op. Fix .golangci.yml, do not delete this check." >&2
    exit 1
fi

missing=0
for entry in "${EXPECTED[@]}"; do
    rule="${entry%%|*}"
    pkg="${entry#*|}"
    if ! grep -qF "import '${pkg}' is not allowed from list '${rule}'" <<<"$fixture_output"; then
        echo "lint-boundaries: FAIL — rule '${rule}' did not reject '${pkg}'." >&2
        missing=1
    fi
done

# ALLOWED is the converse of EXPECTED: imports a fixture makes that a rule
# would report if its carve-out stopped matching. The shared kernel is the one
# platform path a domain, or another kernel package, may import; a rule that
# swallowed it would read as a stricter law and be the old one back.
ALLOWED=(
    "domain|github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
    "kernel|github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
)
for entry in "${ALLOWED[@]}"; do
    rule="${entry%%|*}"
    pkg="${entry#*|}"
    if grep -qF "import '${pkg}' is not allowed from list '${rule}'" <<<"$fixture_output"; then
        echo "lint-boundaries: FAIL — rule '${rule}' rejected '${pkg}', which it must allow." >&2
        missing=1
    fi
done

if [[ "$missing" -ne 0 ]]; then
    echo >&2
    echo "lint-boundaries: golangci-lint reported:" >&2
    echo "$fixture_output" >&2
    exit 1
fi

echo "lint-boundaries: all ${#EXPECTED[@]} dependency-law rules fired as expected"
