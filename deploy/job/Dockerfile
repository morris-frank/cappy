# The image a hosted cappy run is one of: a static binary and its certificates.
#
# Build context is the repository root:
#   docker build -f deploy/job/Dockerfile .
#
# Deliberately not the daemon's image. The worker carries node,
# git, gh, mise and two agent CLIs, because that machine's payload is agents
# running other people's toolchains. The hosted sweep runs one binary against
# Slack, Zotero, the public sources and a bucket, and everything else in an image is attack surface that has
# to be patched — so this shares the repository and nothing else, which is what
# keeps the two from drifting into one image that suits neither.
# Use the builder's native Go toolchain and cross-compile for the target;
# emulating the target toolchain crashes on Apple Silicon.
FROM --platform=$BUILDPLATFORM golang:1.26-bookworm AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
# go.mod and go.sum first so the module download layer survives source edits.
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# CGO off, so the result runs on a base image with no libc at all. The only
# cgo-adjacent need is a timezone database, and cmd/cappy-corpus embeds one — a
# hosted run resolves the operator's zone from the binary rather than from
# /usr/share, which is the same reason `mise run check` can assert the zone
# loads. That import travelled here with the sweep; a cappy-corpus without it puts
# every evening meeting on the wrong day, silently.
#
# cmd/cappy-corpus and not cmd/cappy-worker: `capture pull` and `corpus rebuild` are that binary's
# now, and they left with the tenant credentials, which is the whole reason this
# image exists as something separate from the daemon's.
#
# VERSION is scripts/deploy.sh's `git describe`, so `cappy-corpus --version` in
# the image names the release its bytes are; a bare `docker build` says "dev".
ARG VERSION=dev
# The build cache is a cache mount, not layer content: in the layer, every
# deploy left a fresh ~420MB of it behind until Docker's disk filled.
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-X main.version=$VERSION" -o /out/cappy-corpus ./cmd/cappy-corpus

# Distroless static: certificates, timezone stubs, /etc/passwd, and no shell.
# Pinned by digest, because a tag is a moving target and an image nobody can
# name exactly is one nobody can roll back to.
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /out/cappy-corpus /usr/local/bin/cappy-corpus

# Nonroot, from the base image's own user. A sweep writes to a bucket and to
# nothing on disk, so it needs no writable path and no privilege to drop.
USER nonroot:nonroot

# No default command. The job's argv is the deployment's decision — a tenant
# sweep and an ad-hoc reindex are the same image — and a CMD here would be a
# second place that decision lives, disagreeing with the one in Terraform.
#
# Two coordination points outside this repository, both of them argv:
#
#   - The capture verbs moved under `pull` with the one verb map, so a job
#     passing ["teams", "--json"] now needs ["pull", "teams", "--json"]. The old
#     one is exit 2, which under Cloud Run is a job that fails every scheduled
#     run rather than a message anybody is shown. A bare argv still sweeps all
#     three, because Cloud Run sets CLOUD_RUN_JOB and a bare `pull` reads it.
#     The area-first paths moved it again, to ["capture", "pull", ...], with
#     the old argv a hidden alias for one release (scripts/deploy.sh sets it).
#   - The entrypoint path changed with the binary, so a job overriding the
#     *container command* with /usr/local/bin/mario has been broken since.
#
# Nothing in this checkout can see which a job does — it is Terraform in another
# repository — so both are written down here rather than discovered at 03:00 by
# a sweep that did not run.
ENTRYPOINT ["/usr/local/bin/cappy-corpus"]
