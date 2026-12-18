#!/usr/bin/env bash
# github-webhook-register.sh is `mise run github:webhook`: point
# GitHub's pull-request, review and check deliveries at the hosted worker's
# public /github/webhook, signed with the secret the worker verifies them by.
# It is the operator's step, by hand, once the edge path that lets GitHub reach
# the route around IAP and the secret container exist (the terraform
# repository's change), and again whenever the secret is rotated; deploy.sh
# does not run it, since a hook is GitHub's state and not a build.
#
# With no argument it registers one hook on the CAPPY_GITHUB_OWNER organisation, which
# covers every repository the loop launches in, a new one included, and needs
# the operator's gh to hold admin:org_hook. Named owner/name repositories
# instead each get a hook of their own, for where the organisation's is not
# wanted. Run twice it changes nothing: a hook already delivering to the URL is
# updated in place, its events and secret set again, never duplicated.
#
# The secret is read from Secret Manager, mario-worker-github-webhook-secret,
# as the operator's own gcloud login, and reaches gh on stdin only: never an
# argument, a file or the terminal. The worker reads the same secret
# (cmd/cappy-worker's workerSecrets) and refuses every delivery while it is unset.
#   RELEASE_GCP_PROJECT  the project whose Secret Manager holds it (repository variable)
#   HOSTED_WORKER_URL    the worker's origin, the hook delivering to its
#                        /github/webhook (repository variable)
# Each is read as `gh variable get NAME` where the environment leaves it unset.
set -euo pipefail

secret_id=mario-worker-github-webhook-secret
# Every event surfaceapi's webhookEvents marks a repository stale for.
events='["pull_request","pull_request_review","check_suite","check_run","status"]'

variable() {
  local value=${!1:-}
  if [[ -z $value ]]; then
    value=$(gh variable get "$1" 2>/dev/null) || value=
  fi
  if [[ -z $value ]]; then
    echo "github-webhook-register: $1 is unset and its Actions variable unreadable; this script's header says what it names" >&2
    exit 4
  fi
  printf '%s' "$value"
}

project=$(variable RELEASE_GCP_PROJECT)
worker=$(variable HOSTED_WORKER_URL)
url="${worker%/}/github/webhook"

secret=$(gcloud secrets versions access latest --secret="$secret_id" --project="$project") || {
  echo "github-webhook-register: $secret_id is unreadable in $project; create a version first" >&2
  exit 4
}
if [[ -z $secret ]]; then
  echo "github-webhook-register: $secret_id is empty in $project" >&2
  exit 4
fi
# The payload is written by hand rather than by jq, which a Mac lacks, so a
# secret that would need escaping is refused rather than mangled.
case $secret in
*'"'* | *\\* | *[[:cntrl:]]*)
  echo "github-webhook-register: $secret_id holds a quote, backslash or control character; use a hex secret" >&2
  exit 1
  ;;
esac

payload() {
  printf '{"name":"web","active":true,"events":%s,"config":{"url":"%s","content_type":"json","insecure_ssl":"0","secret":"%s"}}' \
    "$events" "$url" "$secret"
}

# register asks the hooks under $1 (orgs/NAME or repos/OWNER/NAME) for one
# delivering to url, updating it where there is one and creating it where not.
register() {
  local hooks=$1 id
  id=$(gh api --paginate "$hooks/hooks" --jq ".[] | select(.config.url == \"$url\") | .id")
  id=${id%%$'\n'*}
  if [[ -n $id ]]; then
    payload | gh api --method PATCH "$hooks/hooks/$id" --input - --silent
    echo "github-webhook-register: updated $hooks's hook $id to $url"
  else
    payload | gh api --method POST "$hooks/hooks" --input - --silent
    echo "github-webhook-register: created $hooks's hook to $url"
  fi
}

if [[ $# -eq 0 ]]; then
  register "orgs/${CAPPY_GITHUB_OWNER:?set it to the organisation, or name owner/name repositories}"
else
  for repo in "$@"; do
    register "repos/$repo"
  done
fi
