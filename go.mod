// One module, and two refusals measured rather than assumed. A second module
// encapsulates nothing — Go's internal rule checks import paths, not module
// boundaries — and costs an enumeration in every Go task, because ./... is
// module-relative and nothing widens it, with no guard equivalent to
// lint-boundaries.sh. A committed go.work is worse: it is built for editing two
// published modules locally, so with nothing published here it must carry the
// replace it exists to remove; it breaks `go build ./...` in this module, which
// builds fine without it, naming an untagged version rather than the
// workspace; and it puts `go mod tidy` out of reach, so the module cannot be
// proven minimal. What would bring either back is a consumer outside this
// checkout, which needs the shared code promoted out of internal/ first.
module github.com/morris-frank/cappy

go 1.26.0

require (
	charm.land/lipgloss/v2 v2.0.6
	github.com/charmbracelet/colorprofile v0.4.3
	// go-git's own filesystem, named only because its ignore-file loaders take
	// one: worktreestatus reads the global excludes file through it.
	github.com/go-git/go-billy/v6 v6.0.0-alpha.2
	// An alpha deliberately. go-git v5 cannot open any repository carrying
	// extensions.worktreeConfig — the flag git sets the first time `git worktree`
	// is used — because its extension allowlist is camelCase while the lookup
	// lowercases, the format version is never parsed, and SupportsExtension is
	// never consulted. Six of the author's own repositories were unreadable.
	// There will be no v5 fix. Move to stable v6 when one ships; do not
	// "downgrade to stable" v5.
	github.com/go-git/go-git/v6 v6.0.0-alpha.5
	github.com/spf13/cobra v1.10.2
)

require (
	charm.land/bubbletea/v2 v2.0.8
	// Pure Go TOML for the daemon's config.toml, carried across with
	// internal/platform/config: no cgo, and no reason found to prefer an
	// alternative. It lands ahead of its caller on purpose, so that moving the
	// contexts that read a config is an import rewrite and not also a
	// dependency change.
	github.com/BurntSushi/toml v1.6.0
	github.com/atombender/go-jsonschema v0.24.1
	github.com/charmbracelet/x/term v0.2.2
)

// SQLite driver for reading Codex's own state_5.sqlite, read-only
// (internal/intake/adapter/codexrollout). modernc.org/sqlite is a pure-Go driver, chosen over mattn/go-sqlite3 per
// golden rule 7's "prefer the standard library and pure Go" and the rule that
// a native dependency's necessity is recorded at this line. No such necessity
// has come up: it needs no cgo toolchain on either of mario's build targets. So it stays pure Go.
require modernc.org/sqlite v1.56.0

// Direct for cmd/cappy's bundle_darwin.go: finding a translocated Cappy.app's
// download needs getfsstat(2), and dropping its com.apple.quarantine attribute
// Lremovexattr, neither of which the standard library's darwin syscall package
// exports. It was already in the graph indirectly, so this promotes a
// dependency rather than adding one.
require golang.org/x/sys v0.50.0

// Cell-aware truncation and wrapping for internal/platform/theme's width
// helpers. Already in the graph as lipgloss's own text engine, so this promotes
// a dependency rather than adding one — and it is the same code lipgloss
// measures with, so what theme cuts and what lipgloss.Width reports cannot
// disagree. The standard library has no answer here: a rune count says a wide
// glyph is one column and an escape sequence is four.
require github.com/charmbracelet/x/ansi v0.11.8

// Direct because internal/platform/cli parses one flag — the Nerd Font
// opt-out — out of the whole invocation before Cobra runs, and matching the
// flag's text instead would guess at `--flag=false` and at `--`. Cobra's own
// flag layer, already in this graph and by the same author.
require github.com/spf13/pflag v1.0.10

// Socket Mode's websocket for the Slack surface
// (internal/surface/slack/adapter/socket.go): pure Go with no dependencies of
// its own, a context on every call, pings answered while reading. The standard
// library has no websocket client; slack-go/slack (gorilla underneath, and a
// second Web API client), gorilla/websocket (no context) and x/net/websocket
// (which points at this one) were rejected at the adapter's head, and
// .golangci.yml's `slack-websocket` rule holds it to that package.
require github.com/coder/websocket v1.8.15

// The in-process projection of a fetched link's HTML page
// (internal/extract/adapter/readability): readeck's go-readability, the
// maintained fork of go-shiori's port of Mozilla's Readability, finds the
// article, and html-to-markdown writes it. Both pure Go, and both chosen so
// the page is read where its bytes already are: the alternative — a hosted
// reader behind CAPPY_READER_URL, such as r.jina.ai — sends every URL an
// operator captures to a third party, and a link capture promises that only
// the page's own server is asked. That fallback is deliberately absent,
// stated at cmd/cappy-corpus/link.go. They add go-shiori/dom, cascadia,
// gogs/chardet, itlightning/dateparse, JohannesKaufmann/dom and x/text;
// TestBinaryLinks denies cappy-worker internal/extract, so none of it reaches that
// binary.
require (
	codeberg.org/readeck/go-readability/v2 v2.1.2
	github.com/JohannesKaufmann/html-to-markdown/v2 v2.5.2
)

// The TUI components internal/platform/theme styles from the seeded scheme
// (components.go): list, table, viewport, textinput, textarea, help, key and
// paginator. The board draws a hand-built copy of each today — a selection
// cursor three ways, five scroll panes, four fields and a form, the key-hint
// footer and "+N more" — and the TUI component inventory of 2026-09-25 decided
// the TUIs adopt bubbles rather than keep growing copies. Charm's own, over the
// bubbletea and lipgloss already here; it brings atotto/clipboard (textinput's
// paste) and sahilm/fuzzy (list's filter).
require (
	// gitleaks' detect package redacts an agent session before custody
	// (internal/intake/adapter/redact), over the same .gitleaks.toml that
	// `mise run check`'s gitleaks scans the checkout with: one rule set, so a token shape
	// the scan learns is one a held session loses, and ~220 upstream-maintained
	// rules rather than a hand-kept regex list. Measured before adding: +3.4 MB
	// on cappy-corpus (21.0 to 24.4 MB) and 55 modules, most of them archive codecs,
	// viper and zerolog that detect links and redaction never calls. The smaller
	// alternative is a stdlib regexp list for the shapes this corpus holds
	// (Anthropic, OpenAI, GitHub, Slack, Linear, Telegram, Google, AWS, PEM),
	// rejected because it is a second rule set that drifts from the scan's.
	// viper is direct because the adapter reads the rules through it, as gitleaks does.
	github.com/spf13/viper v1.19.0
	github.com/zricethezav/gitleaks/v8 v8.30.1
)

require charm.land/bubbles/v2 v2.2.1

// The meeting projection's Postgres (internal/meeting/adapter/pgprojection):
// pgx is pure Go, so serve and the sweep stay CGO_ENABLED=0 and static;
// cloudsqlconn dials the Cloud SQL instance as the runtime's own identity,
// IAM database auth, with no password or proxy sidecar to hold.
require (
	cloud.google.com/go/cloudsqlconn v1.27.1
	github.com/jackc/pgx/v5 v5.13.0
)

// shine-mp3 encodes the worker's speech as MP3 (internal/transform/speak/
// adapter/mp3, whose doc says why not the providers' own): pure Go, as golden
// rule 7 prefers, and LGPL-2, linked into cappy-worker by the operator's
// 2026-10-29 choice. Its go-audio requirements serve its command, not its
// encoder, and link nowhere here.
require github.com/braheezy/shine-mp3 v0.2.0

// goldmark and bluemonday draw a document as HTML on cappy-corpus serve's /show
// (internal/surface/corpus/app's render.go), already in the graph by glamour:
// goldmark parses, and bluemonday strips what a document's source could inject.
// goldmark-emoji, glamour's already, is GitHub's shortcode table, which a
// Slack message's ":date:" is drawn by (slack.go): data that would otherwise
// be a hand-kept copy of ~1,900 codes.
require (
	github.com/microcosm-cc/bluemonday v1.0.27
	github.com/yuin/goldmark v1.8.2
	github.com/yuin/goldmark-emoji v1.0.5
)

// x/crypto's blake2b verifies cappy's release signature: minisign's default
// algorithm signs a file's BLAKE2b-512, which the standard library does not
// hash. Already in the graph indirectly; ed25519 itself is the stdlib's. See
// internal/platform/selfupdate's release.go for keyless cosign, rejected.
// Its ssh is the team vault's git remote (internal/teamvault/adapter/gitremote):
// the hosted image is distroless, with no ssh or git to run. At the release
// fixing the two ssh channel DoS advisories govulncheck found reachable there.
require golang.org/x/crypto v0.60.0

// glamour draws an agent's markdown in cappy launch's transcript bubbles,
// styled by internal/platform/theme from the seeded scheme (markdown.go):
// agents answer in markdown, and drawn raw its asterisks, backticks and fences
// are noise in a pane a screen wide. Charm's own, over the lipgloss already
// here; it brings goldmark (the parser), bluemonday and chroma, whose
// highlighting theme leaves unused because its palettes are not the scheme's.
// Measured before adding: +6.5 MB on cappy-worker (34.8 to 41.3 MB), most of it
// chroma's lexers, which glamour links whether or not a style names one.
// The rejected alternative is a hand-kept subset parser in theme: a second,
// partial markdown that drifts from what agents write.
require charm.land/glamour/v2 v2.0.1

require (
	cloud.google.com/go/auth v0.24.4 // indirect
	cloud.google.com/go/auth/oauth2adapt v0.3.1 // indirect
	cloud.google.com/go/compute/metadata v0.10.0 // indirect
	cloud.google.com/go/monitoring v1.32.1 // indirect
	cloud.google.com/go/sql v0.7.0 // indirect
	dario.cat/mergo v1.0.2 // indirect
	github.com/BobuSumisu/aho-corasick v1.0.3 // indirect
	github.com/GoogleCloudPlatform/opentelemetry-operations-go/exporter/metric v0.60.0 // indirect
	github.com/GoogleCloudPlatform/opentelemetry-operations-go/internal/resourcemapping v0.63.0 // indirect
	github.com/JohannesKaufmann/dom v0.3.1 // indirect
	github.com/Masterminds/goutils v1.1.1 // indirect
	github.com/Masterminds/semver/v3 v3.3.0 // indirect
	github.com/Masterminds/sprig/v3 v3.3.0 // indirect
	github.com/Microsoft/go-winio v0.6.2 // indirect
	github.com/ProtonMail/go-crypto v1.4.1 // indirect
	github.com/STARRY-S/zip v0.2.3 // indirect
	github.com/alecthomas/chroma/v2 v2.14.0 // indirect
	github.com/andybalholm/brotli v1.2.7 // indirect
	github.com/andybalholm/cascadia v1.3.4 // indirect
	github.com/atotto/clipboard v0.1.4 // indirect
	github.com/aymanbagabas/go-osc52/v2 v2.0.1 // indirect
	github.com/aymerick/douceur v0.2.0 // indirect
	github.com/bodgit/plumbing v1.3.0 // indirect
	github.com/bodgit/sevenzip v1.6.1 // indirect
	github.com/bodgit/windows v1.0.1 // indirect
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/charmbracelet/lipgloss v0.5.0 // indirect
	github.com/charmbracelet/ultraviolet v0.0.0-20260811164956-006e29f97886 // indirect
	github.com/charmbracelet/x/exp/slice v0.0.0-20250327172914-2fdc97757edf // indirect
	github.com/charmbracelet/x/termios v0.1.1 // indirect
	github.com/charmbracelet/x/windows v0.2.2 // indirect
	github.com/clipperhouse/displaywidth v0.11.0 // indirect
	github.com/clipperhouse/uax29/v2 v2.7.0 // indirect
	github.com/cloudflare/circl v1.6.3 // indirect
	github.com/dlclark/regexp2 v1.11.0 // indirect
	github.com/dsnet/compress v0.0.2-0.20230904184137-39efe44ab707 // indirect
	github.com/dustin/go-humanize v1.0.1 // indirect
	github.com/emirpasic/gods v1.18.1 // indirect
	github.com/fatih/semgroup v1.2.0 // indirect
	github.com/felixge/httpsnoop v1.1.0 // indirect
	github.com/fsnotify/fsnotify v1.8.0 // indirect
	github.com/gitleaks/go-gitdiff v0.9.1 // indirect
	github.com/go-git/gcfg/v2 v2.0.2 // indirect
	github.com/go-logr/logr v1.4.4 // indirect
	github.com/go-logr/stdr v1.2.2 // indirect
	github.com/go-shiori/dom v0.0.0-20230515143342-73569d674e1c // indirect
	github.com/goccy/go-yaml v1.19.2 // indirect
	github.com/gogs/chardet v0.0.0-20211120154057-b7413eaefb8f // indirect
	github.com/golang/groupcache v0.0.0-20241129210726-2c02b8208cf8 // indirect
	github.com/google/go-cmp v0.7.0 // indirect
	github.com/google/s2a-go v0.1.11 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/googleapis/enterprise-certificate-proxy v0.3.25 // indirect
	github.com/googleapis/gax-go/v2 v2.27.0 // indirect
	github.com/gorilla/css v1.0.1 // indirect
	github.com/h2non/filetype v1.1.3 // indirect
	github.com/hashicorp/go-version v1.7.0 // indirect
	github.com/hashicorp/golang-lru/v2 v2.0.7 // indirect
	github.com/hashicorp/hcl v1.0.0 // indirect
	github.com/huandu/xstrings v1.5.0 // indirect
	github.com/inconshreveable/mousetrap v1.1.0 // indirect
	github.com/itlightning/dateparse v0.2.1 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.4 // indirect
	github.com/kevinburke/ssh_config v1.6.0 // indirect
	github.com/klauspost/compress v1.20.2 // indirect
	github.com/klauspost/cpuid/v2 v2.3.0 // indirect
	github.com/klauspost/pgzip v1.2.6 // indirect
	github.com/lucasb-eyer/go-colorful v1.4.1 // indirect
	github.com/magiconair/properties v1.8.9 // indirect
	github.com/mattn/go-colorable v0.1.14 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/mattn/go-runewidth v0.0.27 // indirect
	github.com/mholt/archives v0.1.5 // indirect
	github.com/mikelolasagasti/xz v1.0.1 // indirect
	github.com/minio/minlz v1.0.1 // indirect
	github.com/mitchellh/copystructure v1.2.0 // indirect
	github.com/mitchellh/go-wordwrap v1.0.1 // indirect
	github.com/mitchellh/mapstructure v1.5.0 // indirect
	github.com/mitchellh/reflectwalk v1.0.2 // indirect
	github.com/muesli/cancelreader v0.2.2 // indirect
	github.com/muesli/reflow v0.2.1-0.20210115123740-9e1d0d53df68 // indirect
	github.com/muesli/termenv v0.16.0 // indirect
	github.com/ncruces/go-strftime v1.0.0 // indirect
	github.com/nwaples/rardecode/v2 v2.2.0 // indirect
	github.com/pelletier/go-toml/v2 v2.2.3 // indirect
	github.com/pierrec/lz4/v4 v4.1.22 // indirect
	github.com/pjbgf/sha1cd v0.6.0 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	github.com/rivo/uniseg v0.4.7 // indirect
	github.com/rs/zerolog v1.33.0 // indirect
	github.com/sagikazarmark/locafero v0.7.0 // indirect
	github.com/sagikazarmark/slog-shim v0.1.0 // indirect
	github.com/sahilm/fuzzy v0.1.3 // indirect
	github.com/sanity-io/litter v1.5.8 // indirect
	github.com/sergi/go-diff v1.4.0 // indirect
	github.com/shopspring/decimal v1.6.0 // indirect
	github.com/sorairolake/lzip-go v0.3.8 // indirect
	github.com/sosodev/duration v1.4.0 // indirect
	github.com/sourcegraph/conc v0.3.0 // indirect
	github.com/spf13/afero v1.15.0 // indirect
	github.com/spf13/cast v1.7.1 // indirect
	github.com/subosito/gotenv v1.6.0 // indirect
	github.com/tetratelabs/wazero v1.9.0 // indirect
	github.com/ulikunitz/xz v0.5.15 // indirect
	github.com/wasilibs/go-re2 v1.9.0 // indirect
	github.com/wasilibs/wazero-helpers v0.0.0-20240620070341-3dff1577cd52 // indirect
	github.com/xo/terminfo v0.0.0-20220910002029-abceb7e1c41e // indirect
	go.opencensus.io v0.24.0 // indirect
	go.opentelemetry.io/auto/sdk v1.2.2 // indirect
	go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc v0.72.0 // indirect
	go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp v0.72.0 // indirect
	go.opentelemetry.io/otel v1.47.0 // indirect
	go.opentelemetry.io/otel/log v1.47.0 // indirect
	go.opentelemetry.io/otel/metric v1.47.0 // indirect
	go.opentelemetry.io/otel/sdk v1.47.0 // indirect
	go.opentelemetry.io/otel/sdk/metric v1.47.0 // indirect
	go.opentelemetry.io/otel/trace v1.47.0 // indirect
	go.uber.org/multierr v1.11.0 // indirect
	go4.org v0.0.0-20230225012048-214862532bf5 // indirect
	golang.org/x/exp v0.0.0-20260410095643-746e56fc9e2f // indirect
	golang.org/x/net v0.64.0 // indirect
	golang.org/x/oauth2 v0.38.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/text v0.44.0 // indirect
	golang.org/x/time v0.16.0 // indirect
	google.golang.org/api v0.316.0 // indirect
	google.golang.org/genproto v0.0.0-20261118221215-c8830f628b3f // indirect
	google.golang.org/genproto/googleapis/api v0.0.0-20261118221215-c8830f628b3f // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20261118221215-c8830f628b3f // indirect
	google.golang.org/grpc v1.85.0 // indirect
	google.golang.org/protobuf v1.36.12 // indirect
	gopkg.in/ini.v1 v1.67.0 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
	modernc.org/libc v1.74.4 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.11.0 // indirect
)

tool github.com/atombender/go-jsonschema
