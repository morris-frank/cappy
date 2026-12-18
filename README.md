<img src="icons/icon.png" align="left" width="128" hspace="16" alt="cappy icon">

<h3>cappy</h3>

<p>
  <strong>Captures meetings, messages and agent sessions into one searchable corpus, and runs an agent work loop over it.</strong>
  <br>
  <br>
  <a href="https://github.com/morris-frank/cappy/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/morris-frank/cappy/ci.yml?style=flat-square&amp;label=CI&amp;labelColor=2D2825&amp;color=7E9688" alt="CI"></a>
  <a href="go.mod"><img src="https://img.shields.io/badge/go-1.26-7E9688?style=flat-square&amp;labelColor=2D2825" alt="Go 1.26"></a>
  <img src="https://img.shields.io/badge/status-pre--release-7E9688?style=flat-square&amp;labelColor=2D2825" alt="Pre-release">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-7E9688?style=flat-square&amp;labelColor=2D2825" alt="MIT license"></a>
</p>

<br clear="left">

Three binaries, one Go module:

- **`cappy`**, the desk client (macOS menu bar, terminal UI, WSL): dictation, session capture, setup.
- **`cappy-corpus`**, capture and publication: Teams meetings, Slack, HubSpot, Zotero, OneDrive recordings
  and agent sessions, kept as correctable captures and served as a searchable, access-checked corpus.
- **`cappy-worker`**, the credentialed worker that launches agent runs and keeps a record of each.

```bash
mise run setup    # toolchain and hooks
mise run check    # lint, boundaries, tests
mise run build    # dist/cappy, dist/cappy-corpus, dist/cappy-worker
```

Configuration is `config.example.toml` plus the environment (`.env.example`); nothing about a
particular organisation is built in. `AGENTS.md` is the working agreement.
