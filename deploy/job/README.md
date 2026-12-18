# Hosted job image

`Dockerfile` builds the image a hosted cappy run executes: one static binary,
no shell, no toolchain. That binary is `cappy-corpus` — the capture split — and
its entrypoint is `/usr/local/bin/cappy-corpus`.

**The job's `args` must change with the next image push.** The capture verbs
moved under `pull` with the one verb map and then under `capture`, so
`["teams", "--json"]` is now `["capture", "pull", "teams", "--json"]`. A retired
argv is exit 2 against a new image (`["pull", ...]` only after its one release
as a hidden alias), which under Cloud Run is a job that fails every scheduled
run. A bare `capture pull` still sweeps every source: Cloud Run sets
`CLOUD_RUN_JOB`, and it reads it. A job overriding the
*container command* with `/usr/local/bin/mario` has been broken since the binary
rename and needs the same window. Nothing in this checkout can see which a given
job does; the Terraform is in another repository. It is built and pushed only
by `mise run deploy`, as the operator, tagged with the commit sha — see
`scripts/deploy.sh`.

## What configures a run

Nothing in the image. The binary reads its whole configuration from the
environment, and the deployment supplies it:

| Variable | Why |
| --- | --- |
| `CAPPY_GCS_BUCKET` | The whole of the hosted configuration: naming a bucket selects the object store *and* resolves `runtime.Job`, which is what makes a partially failed sweep exit 1 instead of 0. |
| `CAPPY_GCS_PREFIX` | Optional. Defaults to `mario/`; an explicitly empty value is a bucket dedicated to cappy. |
| `CAPPY_SUMMARIES_READERS` | Optional. The comma-separated addresses whose summaries the hosted `pull` regenerates after the sweep, as `config.toml`'s `[summaries] readers` would list them on a workstation. Without it, the summaries pass is not consulted: one log line, never a failure. |
| `CAPPY_OPENROUTER_API_KEY` | Optional. The key the summaries pass asks its model with, and the one a document is converted through Mistral OCR with, from Secret Manager. Absent, the summaries pass is not consulted and every document is held with a "not extracted" note: one log line each, never a failure. |
| `CAPPY_EXTRACT_CONVERTER` | Optional. `mistral-ocr`, the default and only value. A PDF goes to OpenRouter as a fifteen-minute V4 URL the job signs as itself, which needs `roles/iam.serviceAccountTokenCreator` on its own service account; without it a PDF up to 20 MiB goes inline and a larger one is a "could not convert" note. |
| `CAPPY_SEARCH_PROJECT` | Optional. The project whose Vertex AI in `europe-west3` embeds the Meilisearch index's passages and queries, as the runtime identity. Without it, or with its grant refused, the index is not synced and semantic search is not consulted: an ERROR line, never a failure. |
| `CAPPY_CORPUS_INDEX`, `CAPPY_MEILISEARCH_URL`, `CAPPY_MEILISEARCH_KEY` | Optional, and off unless `CAPPY_CORPUS_INDEX` is `meilisearch`: the URL and key alone never switch it on (`cmd/cappy-corpus/meili.go`). On, the pass ensures the Meilisearch `corpus` index and its settings and keeps its documents in step with the corpus (`internal/search/adapter/meilisearch/sync.go`), and serve answers search, listing and semantic search from it (`cmd/cappy-corpus/meili_reads.go`); unconfigured, unreachable or refused is not consulted, an ERROR line and never a failure. |
| `CAPPY_DATA_DIR` | Where the job's `config.toml` is mounted, read for its `[[feeds]]` and `[[literature]]` alone: hosted, custody is the bucket and nothing is written there. Without it the sweep skips `feeds` and `literature` with one log line each. |
| `CAPPY_NCBI_API_KEY` | Optional. Raises PubMed's rate limit for the `[[literature]]` queries. |
| `CAPPY_ZOTERO_API_KEY`, `CAPPY_ZOTERO_GROUP_ID` | Optional. The API key the sweep reads Zotero with, from Secret Manager, and the numeric id of the group library it mirrors. Without either, the sweep skips Zotero with one log line rather than failing. |
| `CAPPY_BLOCKLIST_PEPPER` | Required once the bucket's `blocklist/` holds an entry, from Secret Manager: the key `corpus purge`'s entries are tested by. Without it every capture into that bucket is refused rather than store what it cannot rule out. |

No credential for the bucket. A hosted run authenticates as the runtime service
account through the metadata server, which is the reason to host it on a Google
runtime at all — see `internal/platform/objectstore/gcs`.

`CAPPY_VAULT_DIR` is deliberately absent. A hosted run has no vault: it takes
custody and the workstation publishes from it (`cappy capture render`).

## Where the deployment lives

In the deployment's Terraform repository, not here. The Artifact Registry
repository, the Cloud Run job, its runtime identity, the bucket's object IAM,
the secrets it reads and the schedule are all the deployment's. The job reads no
Graph secret: the sweep has no `teams` row since 2026-10-20. Nor
does it hold BigQuery access: cappy reads no telemetry sink since 2026-11. This
repository knows only that it produces an image and reads environment variables. No CI workflow
builds or pushes it.
