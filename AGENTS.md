# Cappy working agreement

The repository contract for humans and coding agents, Claude Code included.
It states principles; **the enforcement is the decision** — a lint rule, a test,
a doc comment at the line — and this file is only a reading aid to it.

## Golden rules

1. Start with a failing test or executable acceptance example for new behavior.
2. One Go module, no `go.work` (argued at the head of `go.mod`).
3. Business behavior is independent of terminals, filesystems, networks and
   runtimes; a UI, hosted adapter or function is another composition root.
4. A capability lives under `internal/<context>/` as `domain`, `app`, `adapter`,
   `contract`, each only when it has content. No `pkg/`, `common`, `models`,
   `interfaces` or `utils`.
5. Boundaries are build rules. Never weaken lint, tests or package rules to pass.
6. Human-edit `schemas/`; never hand-edit `internal/gen/contract/`. A schema
   change ships regenerated code, compatibility analysis, mapping tests and fixtures.
7. Add dependencies with `go get`, then `go mod tidy`; prefer the standard
   library and pure Go, and record why anything else is necessary.
8. Challenge underspecified or unsafe requests. Turn a repeated mistake into a
   test, lint rule, task or one line here.

## Layout

- `cmd/cappy-worker/` the credentialed worker (static, `CGO_ENABLED=0`),
  `cmd/cappy/` the desk client, `cmd/cappy-corpus/` capture, publication and
  browsing. Three parallel composition roots, each earned by an access or link
  boundary, whose transitive links `binary_links_test.go` pins; see each
  package doc.
- `internal/platform/` shared technical capabilities (`kernel`, `cli`, `theme`,
  `console`, `httpx`, …), never miscellany.
- `schemas/`, `internal/gen/contract/` (generated, committed), `testdata/`.

**A decision lives at the line it constrains.** Prefer a lint rule, then a test
asserting the negative, then a comment. Write separately only a rejected
alternative or a deliberate absence — both fit in a comment; reasoning goes in
the commit message. **One fact, one place**: a second document names the owning
file, never copies it.

## Releases

One version line for the repository, cut by release-please from `main`'s
Conventional Commits (a squash-merged PR's *title* is what it reads). Every
release is a minor (`release_please_test.go`). `--version` is a flag, never a
subcommand. Renaming a `cmd/` directory breaks its module path. Details:
`.github/workflows/release.yml`'s header.

## Dependency law

`domain` imports stdlib, small domain-safe libraries and
`internal/platform/kernel` only; `app` its own domain, declaring ports beside
their consumer; `adapter` implements ports; `cmd/*` wires and holds no rules.
No terminal library in `domain` or `app`. Contexts meet through narrow `app`
APIs, versioned contracts or the kernel — never another context's adapter or
domain. A surface under `internal/surface/` has no inbound edges. Enforced by
`.golangci.yml`'s depguard, proved by `scripts/lint-boundaries.sh`; what a
binary links, by `binary_links_test.go` over `go list -deps`.

Pass `context.Context` first at I/O boundaries, wrap errors with `%w`, no global
mutable state or `init` side effects, log at boundaries.

## Principles

Each is enforced where it names; read the code there, not more prose here.

- **Interaction contract**: exit 0 ok, 1 capability failure, 2 invalid
  invocation, 3 declined, 4 dependency unavailable (incl. missing credential),
  5 conflict, 130 SIGINT. Commands return errors, never print them; stdout is
  the result, everything else stderr. Each root walks its own tree (`cli`).
- **One catalogue, one result**: `internal/platform/console`. A capability lives
  once, in its context; a surface keeps identity and rendering only.
- **Terminal output goes through `theme`** (no lipgloss under `cmd/`), honours
  `NO_COLOR` and fits the terminal.
- **HTTP**: outbound clients via `httpx`, never `http.DefaultClient`, retrying
  only `GET`. Inbound routes are enumerated per listener; a new kind needs its
  own argument. Identified is not entitled: `[[roster]]` grants, deny by default.
- **Access derives from the attendee list** and the reader IAP verified
  (`MayRead`); a `corpus-admin` grant reads and syncs all, on serve and in a vault; a
  `[serve] shared_readers` service account reads the shareable sources alone
  (`sharedReaderKinds`), fetches the team vault and cappy's release mirror; a session's owner
  may share it with the `[[roster]]` (`serve_share.go`). Cappy changes a tenant only where a person opted in.
- **Captures are correctable**: a damaged capture is fixed in place, then
  re-assembled; derived data is a projection; an agent session keeps its
  latest capture alone (`artifactstore/sessions.go`), and a Jamie meeting a
  reader fetches again Jamie's current answer alone (`artifactstore/jamie.go`). Overrides are
  assertions, revoked only by a later record. Writes go through `objectstore`
  or `atomicfile`, never stat-then-write.
- **Capture and publication are separate operations**, because they run in
  separate places.
- **Derived claims carry provenance** (`internal/platform/provenance`):
  measured, derived or inferred, from which inputs, by which model.
- **A model's answer never makes a message sendable** (`llm/app`).
- **Modelled state must be reachable**, and **the corpus defines the contract**:
  a format that cannot hold a real record is the defect.
- **Unknown is not zero**: an unconsulted source, unread quota or unknown
  liveness is drawn as such, never as an absence.
- **Shelling out is evidence**: every process start names its gap in a doc comment.
- **One agent launch, one run** (`runlog`); nothing outside cappy launches one.
- **Shell runs on bash 3.2** (`scripts/lint-shell-portability.sh`).

## Commands

`mise tasks` lists them. Outside `check`, run tests as
`bash scripts/check-slot.sh go test …`. `mise run deploy` is by hand, as the
operator's gcloud login (`scripts/deploy.sh`).

## Definition of done

- `mise run check` is green; new logic has a direct test, a bug fix a
  regression test; generated files and module metadata are clean.
- A changed decision is changed where it lives, and here if the contract changed.
- No secrets or unexplained boundary exceptions.
- **Push a PR and merge it** once `check` is green and rebased onto `main`
  (GitHub's checks do not run, deliberately).
- **Finish the whole arc**; stop only for a decision a person owns — a contract
  or product question, a moved boundary, anything destructive or outward-facing
  nobody asked for. Fix what you find on the way in its own commit.
