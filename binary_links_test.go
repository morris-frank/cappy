package cappy_test

import (
	"bufio"
	"bytes"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestBinaryLinks is what each composition root may and may not link, read off
// the linker's own answer: `go list -deps ./cmd/<binary>`, transitively, on
// every target the binary ships for. It replaced the `*-only` depguard mirrors,
// which saw only a cmd/ file's direct imports and so let cappy reach
// platform/secrets through platform/cli while the rule named secrets as the
// whole argument for a separate binary.
//
// It is an allowlist pinned to today. Anything under internal/ a binary links
// that no `may` prefix covers fails, so a new context is denied to every binary
// until somebody writes it into one — the coverage the shell prover had to
// derive from the tree comes free. A `may` entry nothing links any more fails
// too, so the list shrinks with the graph instead of keeping room for a
// capability that left. `mayNot` is checked first and wins inside a `may`
// prefix; it carries the reason, and must still name a package that exists.
// Platform packages are answered once for every binary, by platformShared and
// platformRestricted, and every one in the module must be in one of them.
//
// The layering rules (domain, app, foreign-*, surface-crosstalk-*, SDKs,
// cmd-styles, tui, kernel, platform) and `no-tenant-connectors` stay in
// .golangci.yml, proved by scripts/lint-boundaries.sh: they are about a
// package's own imports, which is what depguard sees.
func TestBinaryLinks(t *testing.T) {
	roots, err := filepath.Glob("cmd/*/main.go")
	if err != nil {
		t.Fatal(err)
	}
	var binaries []string
	for _, r := range roots {
		binaries = append(binaries, filepath.Base(filepath.Dir(r)))
	}
	for _, b := range binaries {
		if _, ok := binaryLinks[b]; !ok {
			t.Errorf("cmd/%s is a composition root and binaryLinks has no entry for it: what it may link would be whatever it happens to import", b)
		}
	}
	for b := range binaryLinks {
		if !slices.Contains(binaries, b) {
			t.Errorf("binaryLinks names %q, which is not a composition root (no cmd/%s/main.go)", b, b)
		}
	}

	existing := goList(t, nil, "./...")
	for b, l := range binaryLinks {
		for _, d := range l.mayNot {
			if !slices.ContainsFunc(existing, func(p string) bool { return under(p, d.prefix) }) {
				t.Errorf("%s: mayNot %q prefixes no package in the module, so it asserts nothing; point it at what the package is called now, or delete it", b, d.prefix)
			}
		}
	}
	for p := range platformRestricted {
		if !slices.ContainsFunc(existing, func(q string) bool { return under(q, p) }) {
			t.Errorf("platformRestricted names %q, which prefixes no package in the module", p)
		}
	}
	for _, p := range platformShared {
		if !slices.ContainsFunc(existing, func(q string) bool { return under(q, p) }) {
			t.Errorf("platformShared names %q, which prefixes no package in the module", p)
		}
	}
	for _, p := range existing {
		if !under(p, "platform") {
			continue
		}
		restricted := slices.ContainsFunc(slices.Collect(maps.Keys(platformRestricted)), func(r string) bool { return under(p, r) })
		if !restricted && !slices.ContainsFunc(platformShared, func(s string) bool { return under(p, s) }) {
			t.Errorf("internal/%s is a platform package in neither platformShared nor platformRestricted: decide whether every binary may link it, and say so", p)
		}
	}

	linkedShared := map[string]bool{}

	for b, l := range binaryLinks {
		t.Run(b, func(t *testing.T) {
			mayNot := slices.Clone(l.mayNot)
			may := append([]string{"gen"}, l.may...)
			var owned []string
			for p, owners := range platformRestricted {
				switch {
				case len(owners) == 0:
					mayNot = append(mayNot, deny{p, "linked by no binary (platformRestricted)"})
				case slices.Contains(owners, b):
					owned = append(owned, p)
				default:
					mayNot = append(mayNot, deny{p, "restricted to " + strings.Join(owners, ", ")})
				}
			}
			// An owned restricted package sits inside a shared one, or inside
			// another owned one, so it is matched first and most specific
			// first: the grant that names it is the one that links it.
			slices.SortFunc(owned, func(x, y string) int { return len(y) - len(x) })
			used := map[string]bool{}
			for _, tg := range targets {
				for _, p := range goList(t, tg.env(), "./cmd/"+b) {
					if i := slices.IndexFunc(mayNot, func(d deny) bool { return under(p, d.prefix) }); i >= 0 {
						t.Errorf("cmd/%s links internal/%s on %s, and may not: %s", b, p, tg, mayNot[i].why)
						continue
					}
					if i := slices.IndexFunc(owned, func(o string) bool { return under(p, o) }); i >= 0 {
						used[owned[i]] = true
						continue
					}
					if i := slices.IndexFunc(platformShared, func(s string) bool { return under(p, s) }); i >= 0 {
						linkedShared[platformShared[i]] = true
						continue
					}
					i := slices.IndexFunc(may, func(m string) bool { return under(p, m) })
					if i < 0 {
						t.Errorf("cmd/%s links internal/%s on %s, which no `may` entry covers: decide whether this binary may link it, and say so in binaryLinks", b, p, tg)
						continue
					}
					used[may[i]] = true
				}
			}
			for _, m := range append(may, owned...) {
				if !used[m] {
					t.Errorf("cmd/%s may link internal/%s and links nothing under it on any target: delete the entry, so the allowance leaves with the capability", b, m)
				}
			}
		})
	}
	// A shared package is everybody's, not something each binary must use, so
	// it is stale only once no binary links it.
	for _, s := range platformShared {
		if !linkedShared[s] {
			t.Errorf("platformShared names internal/%s and no binary links anything under it on any target: delete the entry, or restrict the package to nobody", s)
		}
	}
}

// links is one binary's answer. Paths are relative to internal/ and match by
// prefix at a path boundary.
type links struct {
	may    []string
	mayNot []deny
}

type deny struct{ prefix, why string }

// platformShared is the platform capability every binary may link, besides the
// generated contracts under gen/, which every binary links. It is enumerated
// rather than the whole of platform/ because a new platform package is a
// decision: one in neither this list nor platformRestricted fails, so whoever
// adds it says whether it is everybody's. An entry covers the packages beneath
// it, and platformRestricted wins inside one.
var platformShared = []string{
	"platform/atomicfile", "platform/banner", "platform/claudeproj", "platform/cli",
	"platform/config", "platform/console", "platform/contenthash", "platform/datadir",
	"platform/entra", "platform/envfile", "platform/fence", "platform/filestamp",
	"platform/gitdir", "platform/httpx", "platform/iap", "platform/idgen",
	"platform/kernel", "platform/keychain", "platform/lease", "platform/objectstore",
	"platform/okf", "platform/oldnames", "platform/progress", "platform/provenance", "platform/quickxor",
	"platform/runtime", "platform/secrets", "platform/steptrace", "platform/tail",
	"platform/theme", "platform/web",
}

// platformRestricted names the platform packages only some binaries may link,
// with their owners; every other binary may not. Each owned one is a write:
// selfupdate installs a binary and execs it, build compiles one from source,
// and gcs is a bucket. The ones with no owner are linked by no binary:
// objectstoretest holds the in-memory store and gcstest a fake bucket, which
// would lose every write a binary made; clitest is imported by test files
// alone; the boundaryfixtures exist only for depguard to fail on. secrets was
// on this list until the list was measured — cmd/cappy links it through
// platform/cli, agentrun/app and surface/api/app.
var platformRestricted = map[string][]string{
	"platform/boundaryfixture":             nil,
	"platform/cli/clitest":                 nil,
	"platform/kernel/boundaryfixture":      nil,
	"platform/objectstore/gcs":             {"cappy-worker", "cappy-corpus"},
	"platform/objectstore/gcs/gcstest":     nil,
	"platform/objectstore/objectstoretest": nil,
	"platform/selfupdate":                  {"cappy-worker", "cappy"},
	"platform/selfupdate/build":            {"cappy-worker"},
}

var binaryLinks = map[string]links{
	// The desk client. Every key it would spend is the worker's, and an
	// operation it offers is a request to the worker's API. It links the
	// desk's own contexts whole, and of a context it shares with the worker
	// only the values and the adapters that read no worker disk.
	"cappy": {
		may: []string{
			"agentrun/app", "agentrun/domain",
			// The desk measures the Claude logins it holds (cmd/cappy's
			// quota_push.go) and hands the worker the readings alone.
			"agentrun/adapter",
			"intake/adapter/note", "intake/domain",
			// The desk finds, reads and sends its own agent sessions; serve
			// redacts and holds them, which is why intake/app stays denied.
			"intake/adapter/claudesession", "intake/adapter/codexrollout", "intake/adapter/localsession",
			"launchpad", "meeting", "publish", "query",
			// Linked transitively, not by a cmd/cappy import: surface/api/app
			// and workspace/adapter/tui import runlog/app;
			// surface/notification/app imports workloop/app.
			"runlog/app", "runlog/domain",
			"workloop/app", "workloop/domain",
			"surface/api", "surface/menubar", "surface/notification",
			"teamvault/adapter/checkout", "teamvault/app", "teamvault/domain",
			"transform/dictate",
			// Scoring alone, over files on this desk (recording_score.go).
			"transform/transcribe/domain",
			"workspace/adapter/tui", "workspace/domain",
		},
		mayNot: []deny{
			{"automation", "the desk takes custody of nothing: that is cmd/cappy-corpus's"},
			{"extract", "the desk takes custody of nothing: that is cmd/cappy-corpus's"},
			{"intake/app", "the desk captures nothing: it copies what serve says the dev may read"},
			{"linear", "CAPPY_LINEAR_API_KEY is the worker's"},
			{"llm", "CAPPY_OPENROUTER_API_KEY is the worker's"},
			{"runlog/adapter", "the desk records no run: the run store is the worker's disk"},
			{"search", "the desk reads no corpus: that is cmd/cappy-corpus's"},
			{"surface/corpus", "the desk serves no corpus: that is cmd/cappy-corpus's"},
			{"surface/slack", "CAPPY_SLACK_BOT_TOKEN and CAPPY_SLACK_APP_TOKEN are the worker's"},
			{"teamvault/adapter/gitremote", "CAPPY_VAULT_DEPLOY_KEY is `cappy-corpus serve`'s"},
			{"transform/dictate/adapter/assemblyai", "ASSEMBLYAI_API_KEY is the worker's; a recording is uploaded to it"},
			{"transform/plaintext", "the desk parses no transcript"},
			{"transform/speak", "the worker returns the audio the desk plays"},
			{"transform/transcribe/adapter", "a recording is uploaded to the worker"},
			{"transform/transcribe/app", "a recording is uploaded to the worker"},
			{"transform/vtt", "the desk parses no transcript"},
			{"workloop/adapter", "the loop is the worker's, steered through its pacing row"},
			{"workspace/adapter/agentsession", "the worker's board names the sessions"},
			{"workspace/adapter/github", "the GitHub token is the worker's"},
			{"workspace/adapter/gitworktree", "the desk asks the worker's worktree-remove"},
			{"workspace/adapter/gogit", "the board is the worker's"},
			{"workspace/adapter/worktreestatus", "the board is the worker's"},
		},
	},
	// The worker: launches agents, serves Slack and the API, holds no tenant connector and
	// no custody, and links none of the desk's cgo.
	"cappy-worker": {
		may: []string{
			"agentrun", "launchpad/app", "linear", "llm",
			// Linked transitively: transcribe/app's RenderNote returns
			// publish.Render. The vault adapter stays cmd/cappy-corpus's.
			"publish/app",
			"query", "runlog",
			"surface/api", "surface/slack",
			"transform/dictate", "transform/plaintext", "transform/speak", "transform/transcribe", "transform/vtt",
			"workloop", "workspace",
		},
		mayNot: []deny{
			{"automation", "the worker starts no hosted job: that is cmd/cappy-corpus's"},
			{"extract", "the worker converts no capture: custody is cmd/cappy-corpus's"},
			{"intake", "the worker takes custody of nothing, and links no tenant connector"},
			{"meeting", "the worker assembles no meeting: the sweep and the notes are cmd/cappy-corpus's"},
			{"search", "the worker searches no corpus: `cappy-corpus serve` decides who reads it"},
			{"surface/corpus", "the corpus is custody, answered by `cappy-corpus serve`"},
			{"surface/menubar", "the menu bar is Cappy.app's, and its AppKit cgo would break CGO_ENABLED=0"},
			{"teamvault", "CAPPY_VAULT_DEPLOY_KEY is `cappy-corpus serve`'s"},
			{"launchpad/adapter", "the desk's focus and host load adapters are cmd/cappy's"},
			{"transform/dictate/adapter/hotkey", "the desk's key is cmd/cappy's"},
		},
	},
	// The capture binary: the only one holding a tenant credential, which is
	// worth a binary of its own only while it launches no agent, serves no
	// chat and replaces no binary.
	"cappy-corpus": {
		may: []string{
			"automation", "extract", "grant", "intake", "llm", "meeting", "publish", "query",
			"runlog", "search", "surface/corpus", "teamvault",
			"transform/plaintext", "transform/vtt",
		},
		mayNot: []deny{
			{"agentrun", "the capture binary launches no agent: the whole argument for a separate binary"},
			{"launchpad", "the capture binary has no desk"},
			{"linear", "CAPPY_LINEAR_API_KEY is the worker's, and keeps cappy's two outbound writes in two artifacts"},
			{"surface/api", "the worker's API launches agents"},
			{"surface/menubar", "the menu bar is Cappy.app's"},
			{"surface/notification", "a Notice is an agent run's"},
			{"surface/slack", "the Slack app's keys are the worker's; CAPPY_SLACK_TOKEN, the reader's, is intake's"},
			{"transform/dictate", "ASSEMBLYAI_API_KEY is the worker's"},
			{"transform/speak", "synthesis is the worker's"},
			{"transform/transcribe", "transcription is the worker's"},
			{"workloop", "a wave starts agents"},
			{"workspace", "nothing it reads or writes is a repository the board walks"},
		},
	},
}

// target is a release target, from .github/workflows/release.yml's matrix.
type target struct{ goos, goarch, cgo string }

var targets = []target{
	{"darwin", "arm64", "1"},
	{"linux", "amd64", "0"},
}

func (tg target) String() string { return tg.goos + "/" + tg.goarch + " cgo=" + tg.cgo }

func (tg target) env() []string {
	return []string{"GOOS=" + tg.goos, "GOARCH=" + tg.goarch, "CGO_ENABLED=" + tg.cgo}
}

// under reports whether pkg is prefix or sits beneath it.
func under(pkg, prefix string) bool {
	return pkg == prefix || strings.HasPrefix(pkg, prefix+"/")
}

// goList returns the module's internal/ packages `go list` names for pattern,
// relative to internal/. Shelling out is the point: the linker's dependency
// graph is the go tool's, and golang.org/x/tools/go/packages would be a
// dependency to ask the same tool the same question.
func goList(t *testing.T, env []string, pattern string) []string {
	t.Helper()
	args := []string{"list"}
	if pattern != "./..." {
		args = append(args, "-deps")
	}
	cmd := exec.CommandContext(t.Context(), "go", append(args, pattern)...)
	cmd.Env = append(os.Environ(), env...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go %s: %v\n%s", strings.Join(cmd.Args[1:], " "), err, stderr.String())
	}
	const prefix = "github.com/morris-frank/cappy/internal/"
	var pkgs []string
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		if p, ok := strings.CutPrefix(sc.Text(), prefix); ok {
			pkgs = append(pkgs, p)
		}
	}
	return pkgs
}
