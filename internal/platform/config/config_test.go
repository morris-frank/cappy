package config_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/config"
)

// The daemon's config.toml arrived here with no test of its own. These are the
// two defaults a caller silently inherits — the project name and the folder
// ordering routing depends on — plus the round trip that proves the struct tags
// still match the file the daemon is pointed at.

func TestProjectEffectiveName(t *testing.T) {
	tests := []struct {
		name    string
		project config.Project
		want    string
	}{
		{name: "explicit name wins", project: config.Project{Path: "/srv/agent/projects/cappy", Name: "the monorepo"}, want: "the monorepo"},
		{name: "defaults to the final path element", project: config.Project{Path: "/srv/agent/projects/cappy"}, want: "cappy"},
		{name: "a bare name is its own final element", project: config.Project{Path: "cappy"}, want: "cappy"},
		{name: "a trailing separator names nothing", project: config.Project{Path: "/srv/agent/projects/"}, want: ""},
		{name: "an empty path names nothing", project: config.Project{}, want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.project.EffectiveName(); got != tt.want {
				t.Errorf("EffectiveName() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestProjectFoldersPutTheRootFirst(t *testing.T) {
	project := config.Project{
		Path:              "/srv/agent/projects/cappy",
		AdditionalFolders: []string{"/srv/agent/projects/cappy-secrets"},
	}

	want := []string{"/srv/agent/projects/cappy", "/srv/agent/projects/cappy-secrets"}
	if got := project.Folders(); !slices.Equal(got, want) {
		t.Errorf("Folders() = %v, want the root first", got)
	}
}

func TestLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	const document = `
[service]
poll_timeout_seconds = 30
quota_probe_interval_seconds = 300
default_task_timeout_seconds = 3600
summary_characters = 3000
require_exact_telemetry = true
scarcity_floor = 0.05

[selector]
command = ["llm"]
model = ""

[[projects]]
path = "/srv/agent/projects/cappy"
primary_branch = "main"
description = "retired"
timeout_seconds = 3600
enabled_harnesses = ["claude", "codex"]

[[endpoints]]
name = "claude"
harness = "claude"
models = ["sonnet", "opus"]
model_weights = { sonnet = 1.0, opus = 2.0 }
window_seconds = 18000

[loop]
quota_floor = 0.2
rolling = false

[rotation]
last = ["milo"]
exclude = ["fraser@acme.example"]

[job]
project = "example-core"

# A table cappy no longer reads, from before the telemetry pull was removed:
# a config.toml that still has one loads, and it is ignored.
[telemetry]
project = "example-core"
table = "example-sink.otel_logs.exported_log"

[dispatch]
knowledge_repository = "acme/notes"

[[feeds]]
name = "seedworld"
url = "https://seedworld.com/feed/"

[[feeds]]
name = "agfundernews"
url = "https://agfundernews.com/feed"
fulltext = true

[[literature]]
name = "maize"
source = "pubmed"
query = "soil microbiome maize"
fulltext = true

[[literature]]
name = "phage"
source = "biorxiv"
category = "microbiology"
keywords = ["soil"]
`
	if err := os.WriteFile(path, []byte(document), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v, want nil", err)
	}

	if cfg.Service.PollTimeoutSeconds != 30 {
		t.Errorf("Service = %+v, want the file's own values", cfg.Service)
	}
	if !slices.Equal(cfg.Selector.Command, []string{"llm"}) {
		t.Errorf("Selector.Command = %v, want the file's own value", cfg.Selector.Command)
	}
	if len(cfg.Projects) != 1 || cfg.Projects[0].EffectiveName() != "cappy" {
		t.Fatalf("Projects = %+v, want one project defaulting its name", cfg.Projects)
	}
	if !slices.Equal(cfg.Projects[0].EnabledHarnesses, []string{"claude", "codex"}) {
		t.Errorf("EnabledHarnesses = %v, want the file's own value", cfg.Projects[0].EnabledHarnesses)
	}
	if cfg.Loop.QuotaFloor != 0.2 {
		t.Errorf("Loop.QuotaFloor = %v, want the file's own value", cfg.Loop.QuotaFloor)
	}
	if r := cfg.Rotation; len(r.First) != 0 || !slices.Equal(r.Last, []string{"milo"}) || !slices.Equal(r.Exclude, []string{"fraser@acme.example"}) {
		t.Errorf("Rotation = %+v, want the file's own pins", r)
	}
	if cfg.Job.Project != "example-core" {
		t.Errorf("Job = %+v, want the file's own project", cfg.Job)
	}
	if cfg.Dispatch.KnowledgeRepository != "acme/notes" {
		t.Errorf("Dispatch = %+v, want the file's own repository", cfg.Dispatch)
	}
	// fulltext is the operator's per-feed decision, so an unset one is false.
	if want := []config.Feed{{Name: "seedworld", URL: "https://seedworld.com/feed/"}, {Name: "agfundernews", URL: "https://agfundernews.com/feed", Fulltext: true}}; !slices.Equal(cfg.Feeds, want) {
		t.Errorf("Feeds = %+v, want %+v", cfg.Feeds, want)
	}
	want := []config.Literature{
		{Name: "maize", Source: "pubmed", Query: "soil microbiome maize", FullText: true},
		{Name: "phage", Source: "biorxiv", Category: "microbiology", Keywords: []string{"soil"}},
	}
	if !slices.EqualFunc(cfg.Literature, want, func(a, b config.Literature) bool {
		return a.Name == b.Name && a.Source == b.Source && a.Query == b.Query && a.Category == b.Category &&
			slices.Equal(a.Keywords, b.Keywords) && a.FullText == b.FullText
	}) {
		t.Errorf("Literature = %+v, want the file's two queries, full text off unless said", cfg.Literature)
	}
}

// The example parses, and names every infrastructure key a command refuses
// to run without: it is the one place today's values are written down.
func TestTheExampleNamesEveryInfrastructureKey(t *testing.T) {
	cfg, err := config.Load(filepath.Join("..", "..", "..", "config.example.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Job.Project == "" || cfg.Dispatch.KnowledgeRepository == "" {
		t.Errorf("job %+v, dispatch %+v: want each key exemplified", cfg.Job, cfg.Dispatch)
	}
}

// The example lists the repositories a worker VM's deploy clones, on the one
// line scripts/deploy.sh reads without a TOML parser.
func TestTheExampleListsTheWorkersRepositories(t *testing.T) {
	cfg, err := config.Load(filepath.Join("..", "..", "..", "config.example.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"morris-frank/cappy"}; !slices.Equal(cfg.Worker.Repositories, want) {
		t.Errorf("worker repositories = %q, want %q", cfg.Worker.Repositories, want)
	}
}

// The example lists the two workers a desk switches between: the local one
// taking no token, the hosted one behind IAP.
func TestTheExampleListsALocalAndAHostedWorker(t *testing.T) {
	cfg, err := config.Load(filepath.Join("..", "..", "..", "config.example.toml"))
	if err != nil {
		t.Fatal(err)
	}
	want := []config.Worker{
		{Name: "local", URL: "http://127.0.0.1:17082"},
		{Name: "hosted", URL: "https://worker.example.com", IAP: true},
	}
	if !slices.Equal(cfg.Workers, want) {
		t.Errorf("workers = %+v, want %+v", cfg.Workers, want)
	}
}

// The example's roster names the operator by address, and a teammate by address and Slack identities.
func TestTheExampleRosterMapsAnAddressToEntitlements(t *testing.T) {
	cfg, err := config.Load(filepath.Join("..", "..", "..", "config.example.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Roster) != 2 {
		t.Fatalf("roster = %+v, want two members", cfg.Roster)
	}
	operator, teammate := cfg.Roster[0], cfg.Roster[1]
	if operator.Name != "Operator" || operator.Email != "operator@example.com" || !slices.Equal(operator.Entitlements, []string{"operator"}) {
		t.Errorf("operator = %+v", operator)
	}
	if !slices.Equal(teammate.Entitlements, []string{"speech", "work-loop"}) {
		t.Errorf("teammate = %+v", teammate)
	}
	if operator.SlackID != "" || operator.SlackHandle != "" || teammate.SlackID != "U0TEAMMATE" || teammate.SlackHandle != "teammate" {
		t.Errorf("slack identities = %q %q, %q %q; want the teammate's alone", operator.SlackID, operator.SlackHandle, teammate.SlackID, teammate.SlackHandle)
	}
}

// The barrier wave is gone, and a file that still chooses it is ignored as
// every unknown key is, rather than refusing the loop its config.
func TestARetiredRollingKeyIsIgnored(t *testing.T) {
	path := filepath.Join(t.TempDir(), config.FileName)
	if err := os.WriteFile(path, []byte("[loop]\nquota_floor = 0.2\nrolling = false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil || cfg.Loop.QuotaFloor != 0.2 {
		t.Fatalf("Load() = %+v, %v; want the floor read and rolling ignored", cfg.Loop, err)
	}
}

// The roster's Telegram id is gone with the surface that read it, and a row
// that still names one keeps loading, the key ignored, rather than refusing
// the worker its roster.
func TestARetiredTelegramRosterKeyIsIgnored(t *testing.T) {
	doc := "[[roster]]\nemail = \"a@example.com\"\ntelegram = 42\nentitlements = [\"speech\"]\n"
	path := filepath.Join(t.TempDir(), config.FileName)
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil || len(cfg.Roster) != 1 || cfg.Roster[0].Email != "a@example.com" || !slices.Equal(cfg.Roster[0].Entitlements, []string{"speech"}) {
		t.Fatalf("Load() roster = %+v, %v; want the row read and telegram ignored", cfg.Roster, err)
	}
	rows, err := config.ParseRoster([]byte(doc))
	if err != nil || len(rows) != 1 || rows[0].Email != "a@example.com" {
		t.Fatalf("ParseRoster() = %+v, %v; want the row read and telegram ignored", rows, err)
	}
}

func TestLoadReportsAMissingFile(t *testing.T) {
	if _, err := config.Load(filepath.Join(t.TempDir(), "absent.toml")); err == nil {
		t.Fatal("Load() error = nil, want a missing file reported rather than an empty config")
	}
}

// A roster handed as bytes, as the worker's Slack roster secret is, reads
// as config.toml's [[roster]] does; a document that is no TOML is an error.
func TestParseRosterReadsRowsFromBytes(t *testing.T) {
	rows, err := config.ParseRoster([]byte(`
[[roster]]
email = "a@example.com"
slack_id = "UA"
slack_handle = "ada"
`))
	if err != nil || len(rows) != 1 || rows[0].Email != "a@example.com" || rows[0].SlackID != "UA" || rows[0].SlackHandle != "ada" {
		t.Fatalf("ParseRoster = %+v, %v", rows, err)
	}
	if _, err := config.ParseRoster([]byte("[[roster]\n")); err == nil {
		t.Error("ParseRoster accepted a document that is no TOML")
	}
}
