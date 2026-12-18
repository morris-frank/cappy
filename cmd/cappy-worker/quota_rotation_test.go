package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	agentrunadapter "github.com/morris-frank/cappy/internal/agentrun/adapter"
	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	agentrundomain "github.com/morris-frank/cappy/internal/agentrun/domain"
)

// fixtureNow is two minutes after the rotation's readings were taken.
var fixtureNow = time.Date(2026, 10, 3, 16, 2, 0, 0, time.UTC)

type marksOf []agentrundomain.Unavailable

func (m marksOf) Mark(context.Context, agentrundomain.Unavailable) error { return nil }
func (m marksOf) List(context.Context) ([]agentrundomain.Unavailable, error) {
	return m, nil
}

// fixtureRotation is a rotation read the way a launch reads it: testdata's
// real profile .claude.json files, each logged in with a token naming the
// real usage answer testdata/claude-usage holds for it, served as the usage
// endpoint. mara holds a seat refusal, milo is pinned last, and fresh is a
// directory nobody logged in to.
func fixtureRotation(t *testing.T, stale bool) []subscriptionQuota {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", "testdata"))
	if err != nil {
		t.Fatal(err)
	}
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, filepath.Join(root, "claude-usage", strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")+".json"))
	}))
	t.Cleanup(endpoint.Close)
	answers := map[string]string{"mara": "spend-room", "fraser": "spend-capped", "milo": "spend-room"}
	var dirs []string
	for _, name := range []string{"mara", "fraser", "mara-at-acme", "team-default-claude-max-5x", "milo", "fresh"} {
		dir := filepath.Join(t.TempDir(), name)
		profile, err := os.ReadFile(filepath.Join(root, "claude-profile", name, ".claude.json"))
		if err != nil {
			t.Fatal(err)
		}
		login := `{"claudeAiOauth":{"accessToken":"` + answers[name] + `","refreshToken":"r","expiresAt":4102444800000}}`
		if err := errors.Join(os.Mkdir(dir, 0o700), os.WriteFile(filepath.Join(dir, ".claude.json"), profile, 0o600),
			os.WriteFile(filepath.Join(dir, ".credentials.json"), []byte(login), 0o600)); err != nil {
			t.Fatal(err)
		}
		dirs = append(dirs, dir)
	}
	env := map[string]string{agentrun.EnvClaudeCredentials: strings.Join(dirs, string(filepath.ListSeparator))}
	getenv := func(k string) string { return env[k] }
	usage := &agentrunadapter.ClaudeUsage{
		Profiles: agentrun.Profiles(context.Background(), getenv, agentrunadapter.ClaudeProfile{}),
		Client:   endpoint.Client(),
		UsageURL: endpoint.URL,
		Now:      func() time.Time { return fixtureNow.Add(-2 * time.Minute) },
	}
	now := fixtureNow
	if stale {
		now = now.Add(40 * time.Minute)
	}
	marks := marksOf{{Name: "mara", Reason: agentrundomain.ReasonNoSeat, Until: now.Add(time.Hour)}}
	entries := agentrun.ReadRotation(context.Background(), getenv,
		agentrunadapter.ClaudeProfile{}, nil, usage, nil, marks,
		agentrundomain.Pins{Last: []string{"milo"}}, now)
	return rotationQuotaRows(entries, now)
}

// block is the named entry's lines: its own and the indented ones under it.
func block(drawn, name string) string {
	var out []string
	for _, line := range strings.Split(ansi.Strip(drawn), "\n") {
		switch {
		case strings.HasPrefix(line, name+" "):
			out = append(out, line)
		case len(out) > 0 && strings.HasPrefix(line, "  "):
			out = append(out, line)
		case len(out) > 0:
			return strings.Join(out, "\n")
		}
	}
	return strings.Join(out, "\n")
}

// One block, every entry measured with its age or unmeasured with its reason,
// orphaned slots named once, and every line inside a 50-column terminal —
// so at 60 and 80 too.
func TestTheRotationBlockOverTheRealFixtures(t *testing.T) {
	var out bytes.Buffer
	renderSubscriptions(&out, workerLines(), fixtureRotation(t, false),
		[]string{"fraser-old", "team-default-claude-max-5x"})
	drawn := out.String()

	for name, wants := range map[string][]string{
		"milo":   {"79% left", "milo@acme.example · fetched 2m ago", "used 5h 0%, 7d 21%", "spend 5.39 of 10.00 EUR", "pinned last in config.toml"},
		"fraser": {"86% left", "spend 100.00 of 100.00 EUR"},
		"mara":   {"seatless", "rests until"},
		"fresh":  {"unmeasured", "the directory states no account"},
	} {
		got := block(drawn, name)
		for _, want := range wants {
			if !strings.Contains(got, want) {
				t.Errorf("%s reads\n%s\nwant %q", name, got, want)
			}
		}
	}
	if strings.Count(drawn, "team-default-claude-max-5x") != 1 || !strings.Contains(drawn, "orphaned") {
		t.Errorf("orphaned slots not named once each:\n%s", drawn)
	}
	for _, line := range strings.Split(strings.TrimRight(drawn, "\n"), "\n") {
		if w := ansi.StringWidth(line); w > 50 {
			t.Errorf("a line is %d wide, more than 50: %q", w, line)
		}
	}
}

// Forty minutes on, the same readings still hold until their windows reset,
// drawn as stale with their age rather than as a fetch just made.
func TestAStaleListSaysSo(t *testing.T) {
	var out bytes.Buffer
	renderSubscriptions(&out, workerLines(), fixtureRotation(t, true), nil)
	if got := block(out.String(), "milo"); strings.Contains(got, "unmeasured") || !strings.Contains(got, "read 42m ago, stale") {
		t.Errorf("milo reads\n%s\nwant stale", got)
	}
}

// codexRotation is a rotation of one codex home, testdata/codex-quota's real
// rollouts read the way a launch reads them.
func codexRotation(t *testing.T, home string) []subscriptionQuota {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join("..", "..", "testdata", "codex-quota", home))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 9, 26, 11, 30, 0, 0, time.UTC)
	env := map[string]string{agentrun.EnvCodexCredential: dir}
	entries := agentrun.ReadRotation(context.Background(), func(k string) string { return env[k] },
		nil, nil, nil, agentrunadapter.CodexRollouts{}, nil, agentrundomain.Pins{}, now)
	return rotationQuotaRows(entries, now)
}

// A codex home is drawn as a reading with the age of the turn that stated it,
// and a home whose rollouts say nothing current is unmeasured, never 0%.
func TestTheCodexHomeIsDrawnAsAReadingWithItsAge(t *testing.T) {
	for home, wants := range map[string][]string{
		"fresh":   {"82% left", "codex · last turn 10m ago", "used 5h 4%, 7d 18%"},
		"spent":   {"spent", "codex · last turn 10m ago", "used 5h 4%, 7d 100%", "rests until"},
		"expired": {"unmeasured", "expired: stated 73d ago"},
		"none":    {"unmeasured", "its rollouts state no rate_limits"},
	} {
		rows := codexRotation(t, home)
		var out bytes.Buffer
		renderSubscriptions(&out, workerLines(), rows, nil)
		got := block(out.String(), home)
		for _, want := range wants {
			if !strings.Contains(got, want) {
				t.Errorf("%s reads\n%s\nwant %q", home, got, want)
			}
		}
	}
}

// Each home in CAPPY_CODEX_HOMES is its own rotation entry, drawn as the one
// home was: the fresh one a reading with its age, the spent one skipped with
// its rest.
func TestEachCodexHomeIsItsOwnEntry(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", "testdata", "codex-quota"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 9, 26, 11, 30, 0, 0, time.UTC)
	env := map[string]string{agentrun.EnvCodexCredentials: filepath.Join(root, "spent") + string(filepath.ListSeparator) + filepath.Join(root, "fresh")}
	rows := rotationQuotaRows(agentrun.ReadRotation(context.Background(), func(k string) string { return env[k] },
		nil, nil, nil, agentrunadapter.CodexRollouts{}, nil, agentrundomain.Pins{}, now), now)
	if len(rows) != 2 || rows[0].Name != "fresh" || rows[1].Name != "spent" {
		t.Fatalf("rows = %+v, want fresh then the spent home skipped", rows)
	}
	var out bytes.Buffer
	renderSubscriptions(&out, workerLines(), rows, nil)
	for home, want := range map[string]string{"fresh": "82% left", "spent": "rests until"} {
		if got := block(out.String(), home); !strings.Contains(got, want) {
			t.Errorf("%s reads\n%s\nwant %q", home, got, want)
		}
	}
}

type heldTokens []agentrun.OwnerToken

func (h heldTokens) OwnerTokens(context.Context) ([]agentrun.OwnerToken, error) { return h, nil }

type usageRows []agentrun.AccountUsage

func (u usageRows) Usage(context.Context) ([]agentrun.AccountUsage, error) { return u, nil }

// quota draws a stored token nothing could measure as unmeasured, in the
// words the endpoint's refusal gave, and never as a meter at zero.
func TestQuotaDrawsAnUnmeasuredStoredTokenInWords(t *testing.T) {
	entries := agentrun.ReadRotation(context.Background(), func(string) string { return "" }, nil,
		heldTokens{{Owner: "ada@acme.example", Token: "sk-ant-oat01-ada-aaaaaaaaaaaaaaaaaaaa"}},
		usageRows{{Account: "ada@acme.example", Status: "stored token: usage refused: HTTP 403"}},
		nil, nil, agentrundomain.Pins{}, fixtureNow)
	lines := rotationLines(rotationQuotaRows(entries, fixtureNow))
	if len(lines) != 1 || lines[0].Name != "ada@acme.example" || lines[0].State != "unmeasured" || lines[0].Read {
		t.Fatalf("lines = %+v, want ada's stored token unmeasured", lines)
	}
	if !strings.Contains(strings.Join(lines[0].Detail, " "), "stored token: usage refused: HTTP 403") {
		t.Errorf("detail = %q, want the refusal's words", lines[0].Detail)
	}
}
