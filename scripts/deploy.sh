#!/usr/bin/env bash
# deploy.sh is `mise run deploy`: install this checkout's cappy-corpus on this
# machine (cappy is `mise run deploy --local`'s; no Mac runs cappy-worker, whose
# local copy would save tasks no worker reads), hand the worker VM its
# deploy.env and workspace where CAPPY_WORKER_INSTANCE names one, push the hosted sweep's image, and point the Cloud Run job at
# it — all as the operator, with their own gcloud login. This is the only thing
# that builds or pushes an image, deliberately: no CI workflow does, so what the
# sweep runs changes only when somebody ran this. The Image workflow that pushed
# on every merge was retired; what would bring CI back is a publisher service
# account in the Core stack with workload identity for this repository, which
# is a terraform decision and not a workflow file.
#
# The job is pinned by digest and not by tag, because a tag moves and a job
# nobody can name exactly is one nobody can roll back.
#
# Every identifier of the tenant it deploys into is the operator's environment,
# not this file's, and an unset one is refused, named, before anything runs.
# Those with a repository variable read as `gh variable get NAME`:
#   RELEASE_GCP_PROJECT        the project: the job, the service, the worker VM
#                              and Secret Manager (repository variable)
#   ENTRA_TENANT, ENTRA_AUDIENCE  the worker API's Entra bearer (repository variables)
#   HOSTED_CORPUS_URL          serve's origin, the worker's vault remote
#                              (repository variable)
#   DEPLOY_GCP_REGION          the job's and service's region, e.g. europe-west3
#   DEPLOY_JOB                 the Cloud Run job the sweep's image is pointed at
#   DEPLOY_IMAGE               the image's Artifact Registry path, untagged
#   DEPLOY_CORPUS_BUCKET       the bucket the worker copies the public corpus from
#                              and holds the chat lock in
#   DEPLOY_IAP_WORKFORCE_POOL  the worker API's IAP workforce pool, locations/global/workforcePools/<id>
#   DEPLOY_IAP_AUDIENCE        that IAP's audience, /projects/<number>/global/backendServices/<id>
# The worker's container carries none of them: they are written to its
# deploy.env, which it reads at start before worker.env.
#
# Not here, and the operator's own step: `mise run github:webhook`
# (scripts/github-webhook-register.sh), which points GitHub's deliveries at the
# worker's /github/webhook, once and again on each rotation of its secret.
set -euo pipefail

for name in RELEASE_GCP_PROJECT ENTRA_TENANT ENTRA_AUDIENCE HOSTED_CORPUS_URL \
  DEPLOY_GCP_REGION DEPLOY_JOB DEPLOY_IMAGE \
  DEPLOY_CORPUS_BUCKET DEPLOY_IAP_WORKFORCE_POOL DEPLOY_IAP_AUDIENCE; do
  if [[ -z ${!name:-} ]]; then
    echo "deploy: $name is unset; scripts/deploy.sh's header says what it names" >&2
    exit 4
  fi
done
project=$RELEASE_GCP_PROJECT
region=$DEPLOY_GCP_REGION
job=$DEPLOY_JOB
image=$DEPLOY_IMAGE

root=$(git rev-parse --show-toplevel)
cd -- "$root"

# The tag is the commit, so a dirty tree would push bytes the tag does not name.
if [[ -n $(git status --porcelain) ]]; then
  echo "deploy: the working tree is dirty; commit first, so the image's tag names its bytes" >&2
  exit 1
fi
# main deploys what origin merged: a checkout left behind would ship old code.
if [[ $(git symbolic-ref --quiet --short HEAD) == main ]]; then
  git fetch --quiet origin main
  if ! git merge --ff-only --quiet origin/main; then
    echo "deploy: main has diverged from origin/main; reconcile it first" >&2
    exit 5
  fi
fi
sha=$(git rev-parse HEAD)
# The one version every binary built here reports, local, worker and image alike.
version=$(git describe --tags --always)

MARIO_BUILD_VERSION=$version mise run build

# cappy-corpus has no upgrade, so it is staged and renamed into place, which is
# atomic on one filesystem. cappy is Cappy.app's, which `mise run deploy --local`
# swaps; ~/bin/cappy may be a link into it.
mkdir -p "$HOME/bin"
for each in cappy-corpus; do
  cp "dist/$each" "$HOME/bin/$each.new"
  mv -f "$HOME/bin/$each.new" "$HOME/bin/$each"
  echo "installed $each at $HOME/bin/$each"
done

# The worker: the deployment's Terraform core/worker runs cappy-worker in a container of
# platform's worker image, which pins its release (platform's images.yml,
# MARIO_VERSION), beside one container per roster member; neither the binary
# nor its units are this script's any more. What is left here is the tenant's
# identifiers, the deploy.env that container reads at start, on the data disk
# where core/worker keeps its home (/mnt/disks/data/host/home, owned by the
# image's uid 10001), and readying its workspace. Skipped where no worker is
# named.
if [[ -n ${CAPPY_WORKER_INSTANCE:-} ]]; then
  zone=${CAPPY_WORKER_ZONE:?CAPPY_WORKER_ZONE names the zone of the worker VM}
  mkdir -p dist/linux-amd64
  # The tenant's identifiers, which the worker's container names only as variables.
  # MARIO_ keys: the release running before vN reads only these, and vN reads
  # them as CAPPY_ (internal/platform/oldnames) until infra writes CAPPY_.
  cat >dist/linux-amd64/deploy.env <<EOF
MARIO_SECRETS_PROJECT=$project
MARIO_CHAT_LOCK_BUCKET=$DEPLOY_CORPUS_BUCKET
MARIO_CORPUS_BUCKET=$DEPLOY_CORPUS_BUCKET
MARIO_IAP_WORKFORCE_POOL=$DEPLOY_IAP_WORKFORCE_POOL
MARIO_IAP_AUDIENCE=$DEPLOY_IAP_AUDIENCE
MARIO_ENTRA_TENANT=$ENTRA_TENANT
MARIO_ENTRA_AUDIENCE=$ENTRA_AUDIENCE
MARIO_VAULT_URL=$HOSTED_CORPUS_URL/vault.git
EOF
  iap=(--project "$project" --zone "$zone" --tunnel-through-iap)
  gcloud compute scp "${iap[@]}" dist/linux-amd64/deploy.env "$CAPPY_WORKER_INSTANCE:"
  # Docker reads it once, at the container's start, so a changed one restarts
  # cappy-worker, and an unchanged one leaves its running lanes alone.
  # shellcheck disable=SC2016 # expanded on the worker, not here
  gcloud compute ssh "$CAPPY_WORKER_INSTANCE" "${iap[@]}" --command '
    set -eu
    # The config directory and the unit are terraform'"'"'s: cappy and worker
    # once it renames them, mario and rosalina before.
    config=/mnt/disks/data/host/home/.config
    env=$config/mario/deploy.env
    [ ! -d "$config/cappy" ] || env=$config/cappy/deploy.env
    unit=rosalina
    ! systemctl cat worker >/dev/null 2>&1 || unit=worker
    if ! sudo cmp -s ~/deploy.env "$env"; then
      sudo install -o 10001 -g 10001 -m 0600 ~/deploy.env "$env"
      sudo systemctl restart "$unit"
      echo "deploy: the worker'"'"'s deploy.env changed; restarted cappy-worker"
    fi
    rm -f ~/deploy.env'

  # Each repository [worker] lists in the worker's own config.toml is cloned
  # or fast-forwarded under the container's MARIO_WORKSPACE_ROOT, over HTTPS
  # with an installation token of the worker's GitHub App, which its cappy-worker
  # mints from the key Secret Manager holds for the VM's identity, and is
  # handed to git in its environment, never written.
  # shellcheck disable=SC2016 # expanded in the worker's container, not here
  gcloud compute ssh "$CAPPY_WORKER_INSTANCE" "${iap[@]}" --command 'c=rosalina; ! sudo docker inspect worker >/dev/null 2>&1 || c=worker; sudo docker exec -i "$c" bash -s' <<'SH'
    set -eu
    root=${CAPPY_WORKSPACE_ROOT:-${MARIO_WORKSPACE_ROOT:?the worker container states no CAPPY_WORKSPACE_ROOT}}
    # A saved task launches nowhere without a LOOP-DENY.md; an absent one is
    # written empty, and one already there, readable or not, is left alone, as
    # is one at its old name, LOOP-DENY, which cappy-worker moves on its first read.
    mkdir -p "$root"
    [ -e "$root/LOOP-DENY" ] || [ -e "$root/LOOP-DENY.md" ] || { : >"$root/LOOP-DENY.md"; echo "deploy: wrote an empty $root/LOOP-DENY.md, denying nothing"; }
    config=${CAPPY_DATA_DIR:-${MARIO_DATA_DIR:-${XDG_DATA_HOME:-$HOME/.local/share}/mario}}/config.toml
    repositories=$(sed -n "/^\[worker\]/,/^\[/s/^[[:space:]]*repositories[[:space:]]*=[[:space:]]*//p" "$config" 2>/dev/null | sed "s/#.*//" | tr -d "[]\" " | tr "," " ")
    [ -n "$repositories" ] || echo "deploy: $config lists no [worker] repositories, so none is cloned" >&2
    # An image from before vN carries the worker under its old name only.
    worker=$(command -v cappy-worker || echo rosalina)
    token=$("$worker" github token)
    export GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=http.https://github.com/.extraheader
    GIT_CONFIG_VALUE_0="AUTHORIZATION: basic $(printf "x-access-token:%s" "$token" | base64 -w0)"
    export GIT_CONFIG_VALUE_0
    for repository in $repositories; do
      case $repository in
        */*/* | */.* | *[!A-Za-z0-9._/-]*) repository= ;;
        [A-Za-z0-9]*/[A-Za-z0-9]*) ;;
        *) repository= ;;
      esac
      [ -n "$repository" ] || { echo "deploy: [worker] repositories names something not owner/name" >&2; exit 1; }
      # The workspace walk expects $root/<owner>/<name>, lowercase.
      dir=$root/$(printf %s "$repository" | tr "[:upper:]" "[:lower:]")
      if [ -d "$dir/.git" ]; then
        git -C "$dir" pull --ff-only --quiet || echo "deploy: $repository did not fast-forward, left as it is" >&2
      else
        mkdir -p "$(dirname "$dir")"
        git clone --quiet "https://github.com/$repository.git" "$dir"
      fi
      echo "deploy: $repository at $(git -C "$dir" rev-parse --short HEAD)"
    done
SH
  echo "readied $CAPPY_WORKER_INSTANCE to run agents"
fi

# The worker's cappy-worker is the latest release tag, built into the platform
# repository's worker image (DEPLOY_PLATFORM_REPO, owner/name) and pinned by the
# deployment's Terraform core/worker. Unpinned, it stays on
# whatever release those two last named, so this moves both: platform's
# MARIO_VERSION (an admin-merged PR, whose Images run builds and pushes the
# image), then core/worker's worker_image (planned and applied as the deployer
# from a worktree, then an admin-merged PR), its images under DEPLOY_AGENT_IMAGES
# (registry/project/repository). Skipped without both checkouts and both names.
platform=${PLATFORM_CHECKOUT:-$root/../platform}
terraform=${TERRAFORM_CHECKOUT:-$root/../terraform}
if [[ -e $platform/.git && -e $terraform/.git && -n ${DEPLOY_PLATFORM_REPO:-} && -n ${DEPLOY_AGENT_IMAGES:-} ]]; then
  git fetch --quiet --tags origin
  release=$(git describe --tags --abbrev=0)
  images=.github/workflows/images.yml
  git -C "$platform" fetch --quiet origin main
  if [[ $(git -C "$platform" show "origin/main:$images" | sed -n -E 's/^  (MARIO|CAPPY)_VERSION: //p') != "$release" ]]; then
    # Through the contents API, so no platform toolchain is needed here.
    branch=chore/mario-worker-${release//./-}
    gh api -X POST "repos/$DEPLOY_PLATFORM_REPO/git/refs" -f "ref=refs/heads/$branch" \
      -f "sha=$(git -C "$platform" rev-parse origin/main)" >/dev/null
    gh api -X PUT "repos/$DEPLOY_PLATFORM_REPO/contents/$images" -f "branch=$branch" \
      -f "message=ci(images): build the worker on mario $release" \
      -f "sha=$(git -C "$platform" rev-parse "origin/main:$images")" \
      -f "content=$(git -C "$platform" show "origin/main:$images" | sed -E "s/^  (MARIO|CAPPY)_VERSION: .*/  \\1_VERSION: $release/" | base64 | tr -d '\n')" >/dev/null
    gh pr create -R "$DEPLOY_PLATFORM_REPO" --head "$branch" --title "ci(images): build the worker on mario $release" \
      --body "mario's \`mise run deploy\`: the worker image follows mario's latest release."
    gh pr merge -R "$DEPLOY_PLATFORM_REPO" "$branch" --squash --admin --delete-branch
    built=$(gh pr view -R "$DEPLOY_PLATFORM_REPO" "$branch" --json mergeCommit --jq .mergeCommit.oid)
    until run=$(gh run list -R "$DEPLOY_PLATFORM_REPO" -w images.yml -e push --commit "$built" --json databaseId --jq '.[0].databaseId') && [[ -n $run ]]; do sleep 10; done
    echo "deploy: platform's Images run $run builds the worker on $release"
    # images.yml cancels a main run when a later push lands; that later run
    # builds the same MARIO_VERSION, so follow it and pin its commit's image.
    until gh run watch -R "$DEPLOY_PLATFORM_REPO" "$run" --exit-status --interval 60 >/dev/null; do
      [[ $(gh run view -R "$DEPLOY_PLATFORM_REPO" "$run" --json conclusion --jq .conclusion) == cancelled ]] || exit 1
      read -r run built < <(gh run list -R "$DEPLOY_PLATFORM_REPO" -w images.yml -b main -e push -L 1 \
        --json databaseId,headSha --jq '.[0] | "\(.databaseId) \(.headSha)"')
      echo "deploy: superseded by a later push; Images run $run builds the worker at $built"
    done
  else
    built=$(gh run list -R "$DEPLOY_PLATFORM_REPO" -w images.yml -b main -e push -s success -L 1 --json headSha --jq '.[0].headSha')
    git -C "$platform" fetch --quiet origin "$built"
    if [[ $(git -C "$platform" show "$built:$images" | sed -n -E 's/^  (MARIO|CAPPY)_VERSION: //p') != "$release" ]]; then
      echo "deploy: platform pins $release but its last pushed image predates it; rerun its Images workflow" >&2
      exit 1
    fi
  fi
  ref=$DEPLOY_AGENT_IMAGES/worker:$built
  pin=$ref@$(gcloud artifacts docker images describe "$ref" --format='value(image_summary.digest)')
  vars=stacks/core/worker/images.auto.tfvars
  git -C "$terraform" fetch --quiet origin main
  if ! git -C "$terraform" show "origin/main:$vars" | grep -qF "\"$pin\""; then
    branch=chore/mario-worker-${release//./-}
    tree=$(mktemp -d)/terraform
    git -C "$terraform" worktree add --quiet -b "$branch" "$tree" origin/main
    sed -i.bak -E -e "s/(rosalina|cappy-worker) at (mario|cappy) v[0-9.]*/cappy-worker at cappy $release/" \
      -e "s|^worker_image = .*|worker_image = \"$pin\"|" "$tree/$vars" && rm "$tree/$vars.bak"
    # terraform's validate requires the editors, runner and worker images to name
    # one platform build, so the other two move with the worker.
    for name in editors runner; do
      ref=$DEPLOY_AGENT_IMAGES/$name:$built
      new=$ref@$(gcloud artifacts docker images describe "$ref" --format='value(image_summary.digest)')
      for f in "$tree"/stacks/*/*/images.auto.tfvars; do
        sed -i.bak "s|agent-images/$name:[0-9a-f]\{40\}@sha256:[0-9a-f]\{64\}|${new#"${DEPLOY_AGENT_IMAGES%/*}/"}|" "$f" && rm "$f.bak"
      done
    done
    (
      cd "$tree"
      mise trust --quiet
      git commit --quiet -am "chore(agent-images): run cappy-worker at mario $release" \
        -m "Editors, runner and worker images from platform's Images run at $built."
      git push --quiet -u origin "$branch"
      gh pr create --fill
      # Merge on green checks only, then plan and apply from main, never from the branch.
      sleep 20
      gh pr checks "$branch" --watch >/dev/null ||
        { echo "deploy: $branch checks failed: not merged, nothing applied" >&2; exit 1; }
      gh pr merge "$branch" --squash --admin --delete-branch
      git fetch --quiet origin main && git switch --quiet --detach origin/main
      for stack in core/worker core/claude-runner apps/workbench; do
        out=$(mise run plan "$stack" --as-deployer | tee /dev/stderr)
        apply=$(sed -n 's/^  terraform -chdir=/terraform -chdir=/p' <<<"$out")
        [[ -n $apply ]] || continue
        # Applied at once, unasked: a plan left waiting at a prompt goes stale
        # when another deploy (platform's pin) applies the same stack meanwhile.
        eval "mise exec -- $apply"
      done
    )
    git -C "$terraform" worktree remove --force "$tree"
    git -C "$terraform" branch -D "$branch" >/dev/null 2>&1 || true
    # The apply only changes the VMs' metadata: a startup script pulls the image
    # and restarts the containers when it runs again. The editors follow their
    # restart policy (02:00); the claude-runner waits for its next boot.
    if [[ -n ${CAPPY_WORKER_INSTANCE:-} ]]; then
      gcloud compute ssh "$CAPPY_WORKER_INSTANCE" --project "$project" --zone "${CAPPY_WORKER_ZONE:?}" \
        --tunnel-through-iap --command 'sudo google_metadata_script_runner startup'
    fi
    echo "deploy: core/worker runs cappy-worker at $release"
  fi
fi

# linux/amd64 is what Cloud Run runs, whatever this machine is.
gcloud auth print-access-token |
  docker login -u oauth2accesstoken --password-stdin "https://${image%%/*}"
docker buildx build --platform linux/amd64 -f deploy/job/Dockerfile \
  --build-arg "VERSION=$version" \
  -t "$image:$sha" --push .

digest=$(gcloud artifacts docker images describe "$image:$sha" \
  --project "$project" --format='value(image_summary.digest)')
# The argv moves with the image, in one update: an image answers only to the
# verbs it was built with: since #380 the sweep is `pull teams`, not `teams`, and
# since the area-first paths it is `capture pull teams`.
# The deployment's Terraform ignores both fields after creation for this reason.
#
# A bare `capture pull` sweeps every hosted source, and fails its slack row on a
# job holding no token, so it is the argv only once the job holds
# MARIO_SLACK_TOKEN. Its hubspot row is not consulted without MARIO_HUBSPOT_TOKEN.
args=capture,pull,teams
if gcloud run jobs describe "$job" --project "$project" --region "$region" \
  --format='value(spec.template.spec.template.spec.containers[0].env)' | grep -qE '(MARIO|CAPPY)_SLACK_TOKEN'; then
  args=capture,pull
fi
gcloud run jobs update "$job" --project "$project" --region "$region" \
  --image "$image@$digest" --args="$args"
echo "pointed $job at $image@$digest, as $args"

# The team's corpus is the same image serving `serve` behind core/gateway's
# IAP. The deployment's Terraform creates the service and ignores its image and argv
# after that, as it does the job's; until it exists there is nothing to move.
service=mario-corpus
if gcloud run services describe "$service" --project "$project" --region "$region" >/dev/null 2>&1; then
  gcloud run services update "$service" --project "$project" --region "$region" \
    --image "$image@$digest" --args=serve
  echo "pointed $service at $image@$digest"
fi
