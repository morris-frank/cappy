package main

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/secrets"
	slackapp "github.com/morris-frank/cappy/internal/surface/slack/app"
)

// logLines captures what slog's default logger says for the rest of t.
func logLines(t *testing.T) func() []string {
	t.Helper()
	var mu sync.Mutex
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(lockedWriter{&mu, &buf}, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return strings.Split(strings.TrimSpace(buf.String()), "\n")
	}
}

type lockedWriter struct {
	mu  *sync.Mutex
	buf *bytes.Buffer
}

func (w lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

// Acceptance 5: with no bot token, no app token or neither, the Slack
// surface is one log line naming both keys and returns at once, so watch,
// which started it beside the API, runs on; the board's chat badge says
// Slack is off, not unknown.
func TestSlackWithoutAKeyIsOneLineAndWatchRunsOn(t *testing.T) {
	for _, tc := range []struct{ name, bot, app string }{
		{"neither", "", ""},
		{"no bot token", "", "xapp-1"},
		{"no app token", "xoxb-1", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dataRoot(t, "")
			t.Setenv(envSlackBotToken, tc.bot)
			t.Setenv(envSlackAppToken, tc.app)
			lines := logLines(t)

			state := &chatState{}
			done := make(chan struct{})
			go func() { defer close(done); serveSlack(t.Context(), state) }()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("the Slack surface kept running without its keys")
			}
			got := lines()
			if len(got) != 1 || !strings.Contains(got[0], envSlackBotToken) || !strings.Contains(got[0], envSlackAppToken) {
				t.Errorf("logged %q, want one line naming both keys", got)
			}
			if r := state.reading(); !r.Known || r.Polling || r.Why == "" {
				t.Errorf("the badge reads %+v, want Slack known to be off, and why", r)
			}
		})
	}
}

// The worker reads the Slack app's two keys from Secret Manager under the
// names terraform's core/worker declares, and never the intake reader's.
func TestTheWorkerReadsTheSlackAppsKeys(t *testing.T) {
	if workerSecrets[envSlackBotToken] != "mario-worker-slack-bot-token" || workerSecrets[envSlackAppToken] != "mario-worker-slack-app-token" {
		t.Errorf("slack keys = %q, %q", workerSecrets[envSlackBotToken], workerSecrets[envSlackAppToken])
	}
	if _, ok := workerSecrets["CAPPY_SLACK_TOKEN"]; ok {
		t.Error("the worker reads CAPPY_SLACK_TOKEN, the intake reader's key, which only cappy-corpus links")
	}
}

// The app's lock is under a key of its own, naming the app token by a digest
// only.
func TestTheSlackLockKeyIsItsOwnAndCarriesNoToken(t *testing.T) {
	key := surfaceLockKey("slack", "xapp-1-secret")
	if !strings.HasPrefix(key, "locks/slack-") || len(strings.TrimSuffix(strings.TrimPrefix(key, "locks/slack-"), ".json")) != 16 {
		t.Errorf("key = %q, want locks/slack-<16 hex>.json", key)
	}
	if strings.Contains(key, "secret") || key == surfaceLockKey("other", "xapp-1-secret") {
		t.Errorf("key %q carries the token or is another surface's", key)
	}
}

// The Slack surface's half of the conformance walk: the catalogue's Slack
// rows and what the surface answers are one set, and it is not empty.
func TestEverySlackOperationIsRoutedAndNothingElseIs(t *testing.T) {
	catalogue := console.Default()
	if err := catalogue.Conformance(console.SurfaceSlack, slackapp.Routed()); err != nil {
		t.Error(err)
	}
	if len(catalogue.For(console.SurfaceSlack)) == 0 {
		t.Error("the catalogue binds nothing to slack, so it answers nothing")
	}
}

// slackWeb is the Web API a wired handler is tested against.
type slackWeb struct{ replies []string }

func (w *slackWeb) React(context.Context, string, string, string) error { return nil }
func (w *slackWeb) Thread(_ context.Context, _, ts string) ([]slackapp.Message, error) {
	return []slackapp.Message{{User: "UMEMBER", Text: "<@UMARIO> rotate the key", TS: ts}}, nil
}

func (w *slackWeb) Permalink(_ context.Context, channel, ts string) (string, error) {
	return "https://acme.slack.com/archives/" + channel + "/p" + ts, nil
}

func (w *slackWeb) Reply(_ context.Context, _, _, text string) error {
	w.replies = append(w.replies, text)
	return nil
}

// slackRoster is a Secret Manager holding only the Slack roster secret,
// or failing every read with err.
type slackRoster struct {
	roster string
	err    error
}

func (r slackRoster) Access(_ context.Context, id string) (secrets.Value, error) {
	if r.err != nil {
		return "", r.err
	}
	if id != slackRosterSecret || r.roster == "" {
		return "", secrets.ErrNotFound
	}
	return secrets.Value(r.roster), nil
}

const memberRoster = `
[[roster]]
email = "Member@example.com"
slack_id = "UMEMBER"
slack_handle = "member"
`

// wiredSlack is the handler watch builds over cfgTOML and a Slack roster
// store, with no Linear or model key, and the Web API it answers through.
func wiredSlack(t *testing.T, cfgTOML string, store secrets.Store) (string, *slackapp.Handler, *slackWeb) {
	t.Helper()
	root := dataRoot(t, cfgTOML)
	t.Setenv("CAPPY_LINEAR_API_KEY", "")
	t.Setenv("LINEAR_API_KEY", "")
	t.Setenv("CAPPY_OPENROUTER_API_KEY", "")
	t.Setenv("OPENROUTER_API_KEY", "")
	cfg, err := config.LoadFromDataDir()
	if err != nil {
		t.Fatal(err)
	}
	web := &slackWeb{}
	handler, err := slackHandler(t.Context(), cfg, func(string) string { return "" }, store, root, web)
	if err != nil {
		t.Fatal(err)
	}
	return root, handler, web
}

var memberMention = slackapp.Event{ID: "Ev1", Type: "app_mention", Channel: "C1", User: "UMEMBER", Text: "<@UMARIO> rotate the key", TS: "1.1", Self: "UMARIO", SelfApp: "AMARIO"}

// Acceptance 6, the wired half: a granted member's mention, through the
// handler watch builds, writes one shared task into the library and nothing
// else under the data root — no queue entry, no run, no started record —
// so nothing on this path launches an agent. The Slack id is the roster
// secret's and the grant config.toml's, joined by email.
func TestASlackMentionWritesOnlyTheLibrary(t *testing.T) {
	root, handler, web := wiredSlack(t, `
[[roster]]
name = "Member"
email = "member@example.com"
entitlements = ["work-loop"]
`, slackRoster{roster: memberRoster})

	if err := handler.Handle(t.Context(), memberMention); err != nil {
		t.Fatalf("Handle: %v", err)
	}

	tasks, err := taskLibrary(root).List()
	if err != nil || len(tasks) != 1 {
		t.Fatalf("library = %v, %v; want one task", tasks, err)
	}
	if !tasks[0].Shared || tasks[0].Origin != "slack:member@example.com" {
		t.Errorf("saved %+v, want shared, by slack:member@example.com", tasks[0])
	}
	if len(web.replies) != 1 || !strings.Contains(web.replies[0], "member@example.com") {
		t.Errorf("replies = %q", web.replies)
	}
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if rel != config.FileName && !strings.HasPrefix(rel, "tasks"+string(filepath.Separator)) {
			t.Errorf("a mention wrote %s, beyond the library", rel)
		}
		return nil
	})
}

// A person config.toml grants, even naming a slack_id there, has no Slack
// identity on the worker without a row in the roster secret: declined in
// words naming where the id belongs, and nothing saved.
func TestAGrantWithNoSlackRosterRowIsDeclined(t *testing.T) {
	root, handler, web := wiredSlack(t, `
[[roster]]
name = "Member"
email = "member@example.com"
slack_id = "UMEMBER"
entitlements = ["work-loop"]
`, slackRoster{roster: `
[[roster]]
email = "other@example.com"
slack_id = "UOTHER"
`})

	if err := handler.Handle(t.Context(), memberMention); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(web.replies) != 1 || !strings.Contains(web.replies[0], "declined") || !strings.Contains(web.replies[0], "terraform's Slack roster") {
		t.Errorf("replies = %q, want the unmapped decline", web.replies)
	}
	if tasks, err := taskLibrary(root).List(); err != nil || len(tasks) != 0 {
		t.Errorf("library = %v, %v; want nothing saved", tasks, err)
	}
}

// An absent, unreadable or unparseable roster secret, or no Secret Manager to
// read it from, is one log line naming the secret and no Slack identities:
// the handler still answers, declining in words.
func TestAnUnreadableSlackRosterIsOneLineAndNoIdentities(t *testing.T) {
	for _, tc := range []struct {
		name  string
		store secrets.Store
	}{
		{"no store", nil},
		{"absent", slackRoster{}},
		{"unreadable", slackRoster{err: errors.New("permission denied")}},
		{"not toml", slackRoster{roster: "[[roster]\n"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lines := logLines(t)
			_, handler, web := wiredSlack(t, `
[[roster]]
name = "Member"
email = "member@example.com"
slack_id = "UMEMBER"
entitlements = ["work-loop"]
`, tc.store)
			got := lines()
			if len(got) != 1 || !strings.Contains(got[0], slackRosterSecret) {
				t.Errorf("logged %q, want one line naming %s", got, slackRosterSecret)
			}
			if err := handler.Handle(t.Context(), memberMention); err != nil {
				t.Fatalf("Handle: %v", err)
			}
			if len(web.replies) != 1 || !strings.Contains(web.replies[0], "declined") {
				t.Errorf("replies = %q, want a decline", web.replies)
			}
		})
	}
}

// ownerTokensOf is a token store holding one token per owner listed, or one
// that cannot be read where err is set.
type ownerTokensOf struct {
	owners []string
	err    error
}

func (o ownerTokensOf) OwnerTokens(context.Context) ([]agentrun.OwnerToken, error) {
	if o.err != nil {
		return nil, o.err
	}
	held := make([]agentrun.OwnerToken, 0, len(o.owners))
	for _, owner := range o.owners {
		held = append(held, agentrun.OwnerToken{Owner: owner, Token: "sk-ant-oat01-x", ConfigDir: "/x"})
	}
	return held, nil
}

// The handler's subscription port is the stored Claude tokens by owner:
// an address holds one where a token names it, email case aside, nobody
// does with no store, and an unreadable store is an error, never a no.
func TestSlackSubscriptionsAreTheStoredClaudeTokens(t *testing.T) {
	for _, tc := range []struct {
		name    string
		owners  agentrun.OwnerTokens
		want    bool
		wantErr bool
	}{
		{"a token names them", ownerTokensOf{owners: []string{"other@example.com", "Member@Example.com"}}, true, false},
		{"no token names them", ownerTokensOf{owners: []string{"other@example.com"}}, false, false},
		{"no store", nil, false, false},
		{"an unreadable store", ownerTokensOf{err: errors.New("permission denied")}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := slackSubscriptions{owners: tc.owners}.Holds(t.Context(), "member@example.com")
			if got != tc.want || (err != nil) != tc.wantErr {
				t.Errorf("Holds = %v, %v; want %v, error %v", got, err, tc.want, tc.wantErr)
			}
		})
	}
}

// countingRoster is a Secret Manager whose roster secret can change, or start
// failing, after the handler was built, and which counts its reads.
type countingRoster struct {
	mu     sync.Mutex
	roster string
	err    error
	reads  int
}

func (r *countingRoster) Access(_ context.Context, id string) (secrets.Value, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reads++
	if r.err != nil {
		return "", r.err
	}
	if id != slackRosterSecret || r.roster == "" {
		return "", secrets.ErrNotFound
	}
	return secrets.Value(r.roster), nil
}

func (r *countingRoster) set(roster string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.roster, r.err = roster, err
}

func (r *countingRoster) read() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.reads
}

const grantsBoth = `
[[roster]]
name = "Member"
email = "member@example.com"
entitlements = ["work-loop"]

[[roster]]
name = "Other"
email = "other@example.com"
entitlements = ["work-loop"]
`

const otherRoster = `
[[roster]]
email = "other@example.com"
slack_id = "UOTHER"
`

// A member added to the roster secret after the worker started is mapped on
// their next mention, with no restart; a second miss within the minute reads
// the secret no more, and one after it does.
func TestAMemberAddedToTheSlackRosterIsMappedWithoutARestart(t *testing.T) {
	store := &countingRoster{roster: otherRoster}
	now := time.Date(2026, 11, 14, 9, 0, 0, 0, time.UTC)
	directory := rosterSlack(t.Context(), store, func() time.Time { return now })
	if got := store.read(); got != 1 {
		t.Fatalf("start read the secret %d times, want once", got)
	}

	store.set(otherRoster+memberRoster, nil)
	if address, ok := directory.Address(t.Context(), "UMEMBER"); !ok || address != "member@example.com" {
		t.Fatalf("Address(UMEMBER) = %q, %v after the secret named them", address, ok)
	}
	if got := store.read(); got != 2 {
		t.Fatalf("the miss read the secret %d times in all, want 2", got)
	}

	now = now.Add(30 * time.Second)
	if _, ok := directory.Address(t.Context(), "UNOBODY"); ok {
		t.Fatal("UNOBODY was mapped")
	}
	if got := store.read(); got != 2 {
		t.Errorf("a second miss within the minute read the secret again (%d reads)", got)
	}
	if _, ok := directory.Address(t.Context(), "UMEMBER"); !ok {
		t.Error("a hit stopped mapping")
	}

	now = now.Add(31 * time.Second)
	_, _ = directory.Address(t.Context(), "UNOBODY")
	if got := store.read(); got != 3 {
		t.Errorf("a miss after the minute read the secret %d times in all, want 3", got)
	}
}

// The wired half: a mention by a member the secret named only after start is
// saved, not declined as unmapped.
func TestASlackMentionByANewlyAddedMemberIsSaved(t *testing.T) {
	store := &countingRoster{roster: otherRoster}
	root, handler, web := wiredSlack(t, grantsBoth, store)
	store.set(otherRoster+memberRoster, nil)

	if err := handler.Handle(t.Context(), memberMention); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if tasks, err := taskLibrary(root).List(); err != nil || len(tasks) != 1 {
		t.Errorf("library = %v, %v; want the newly mapped member's task", tasks, err)
	}
	if len(web.replies) != 1 || strings.Contains(web.replies[0], "declined") {
		t.Errorf("replies = %q, want no decline", web.replies)
	}
}

// A refresh that cannot read the secret keeps the last good directory and
// says so in one line.
func TestAnUnreadableRefreshKeepsTheLastGoodDirectory(t *testing.T) {
	store := &countingRoster{roster: memberRoster}
	now := time.Date(2026, 11, 14, 9, 0, 0, 0, time.UTC)
	directory := rosterSlack(t.Context(), store, func() time.Time { return now })
	lines := logLines(t)

	store.set("", errors.New("permission denied"))
	if _, ok := directory.Address(t.Context(), "UNOBODY"); ok {
		t.Fatal("UNOBODY was mapped")
	}
	if got := store.read(); got != 2 {
		t.Fatalf("reads = %d, want the miss to try once", got)
	}
	if address, ok := directory.Address(t.Context(), "UMEMBER"); !ok || address != "member@example.com" {
		t.Errorf("Address(UMEMBER) = %q, %v; the last good directory was dropped", address, ok)
	}
	if got := lines(); len(got) != 1 || !strings.Contains(got[0], slackRosterSecret) || !strings.Contains(got[0], "permission denied") {
		t.Errorf("logged %q, want one line naming the secret and the error", got)
	}
}
