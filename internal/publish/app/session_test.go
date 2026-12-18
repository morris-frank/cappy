package app_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/okf"
	app "github.com/morris-frank/cappy/internal/publish/app"
)

// sessionGolden is the one session note every caller's test compares its own
// bytes with: chat's transcript.md and the sessions tab's shift+enter each
// map testdata/publish/session.json into what they read and must arrive here.
// The fixture states only what both can hold — identity, repository, branch and turns; a window, an outcome and an
// owner are each tested where a caller has them.
var sessionGolden = filepath.Join("..", "..", "..", "testdata", "publish", "session-note.golden.md")

func fixtureSession(t *testing.T) app.Session {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "publish", "session.json"))
	if err != nil {
		t.Fatal(err)
	}
	var session app.Session
	if err := json.Unmarshal(raw, &session); err != nil {
		t.Fatal(err)
	}
	return session
}

func TestASessionNoteMatchesTheGolden(t *testing.T) {
	got := app.RenderSession(fixtureSession(t))
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(sessionGolden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(sessionGolden)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("the session note drifted from the golden.\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

// The facts are frontmatter and the body opens on its heading: no bullet
// header restating them where a reader of the body would trip over it.
func TestASessionNoteHoldsItsFactsInFrontmatter(t *testing.T) {
	session := fixtureSession(t)
	session.Title = "Nitrate panel review"
	session.StartedAt = time.Date(2026, 8, 4, 11, 0, 0, 0, time.FixedZone("CEST", 2*60*60))
	session.EndedAt = time.Date(2026, 8, 4, 9, 12, 30, 0, time.UTC)
	session.Outcome = "failed"
	session.Owner = "mara@acme.test"
	session.Cwd = "/home/operator/code/mario"
	note := app.RenderSession(session)
	for key, want := range map[string]string{
		app.TypeKey: "note", "sessionId": session.SessionID, "agent": "claude-code",
		"repository": "morris-frank/cappy", "cwd": "/home/operator/code/mario", "branch": "feat/nitrate-panel", "startedAt": "2026-08-04T09:00:00Z",
		"endedAt": "2026-08-04T09:12:30Z", "outcome": "failed", "owner": "mara@acme.test",
		"marioClaim": "derived",
	} {
		if got := okf.Value(note, key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	if !strings.Contains(note, "model:\n  - \"claude-opus-5-5\"\n") {
		t.Errorf("model is not the conversation's one model:\n%s", note)
	}
	body := note[strings.Index(note, okf.BeginFence):]
	if !strings.HasPrefix(body, okf.BeginFence+"\n# Nitrate panel review\n\n## user") {
		t.Errorf("the body does not open on its heading then its first turn:\n%s", body)
	}
	if strings.Contains(body, "- **") {
		t.Errorf("the body restates its facts as a bullet header:\n%s", body)
	}
}

// A tool's output never reaches the note, and a successful tool turn draws
// nothing: the call is on the assistant turn that made it.
func TestASessionNoteDrawsCallsAndFailuresButNoToolOutput(t *testing.T) {
	note := app.RenderSession(fixtureSession(t))
	for _, want := range []string{"- `Read` trials/2026-07/nitrate.csv\n", "## tool Bash failed · 2026-08-04 09:00:31 UTC\n", "_cut short of what its source held_"} {
		if !strings.Contains(note, want) {
			t.Errorf("the note lacks %q:\n%s", want, note)
		}
	}
	for _, never := range []string{"A1,14.2", "FAIL trial", "## tool Read", "Nitrate panel review"} {
		if strings.Contains(note, never) {
			t.Errorf("the note carries %q:\n%s", never, note)
		}
	}
}

// What nobody knew is no line at all, and a session that could not be read
// says why under a heading that still names it.
func TestASessionNoteOmitsWhatNobodyKnew(t *testing.T) {
	note := app.RenderSession(app.Session{Unreadable: "custody gone"})
	for _, key := range []string{"sessionId", "agent", "model", "repository", "cwd", "startedAt", "endedAt", "outcome", "owner", "tags"} {
		if strings.Contains(note, "\n"+key+":") {
			t.Errorf("an unknown %s is written:\n%s", key, note)
		}
	}
	if !strings.Contains(note, "# Agent session\n\n_the session could not be read: custody gone_\n") {
		t.Errorf("an unreadable session does not say why:\n%s", note)
	}
}

// Each tag is written with its claim, an inference's model named, so the
// note never says a model's reading as a person's word.
func TestASessionNoteNamesEachTagsClaim(t *testing.T) {
	session := fixtureSession(t)
	session.Tags = []app.SessionTag{
		{Name: "field-trials", Claim: "asserted"},
		{Name: "acmeseeds", Claim: "inferred", Model: "openai/gpt-5-mini"},
	}
	note := app.RenderSession(session)
	want := "tags:\n" +
		"  - name: \"field-trials\"\n    claim: asserted\n" +
		"  - name: \"acmeseeds\"\n    claim: inferred\n    model: \"openai/gpt-5-mini\"\n"
	if !strings.Contains(note, want) {
		t.Errorf("the note's tags are not each named with its claim:\n%s", note)
	}
}

// Republishing a session note converges: its keys are its own territory.
func TestASessionNoteUpdatesInPlace(t *testing.T) {
	session := fixtureSession(t)
	first := app.RenderSession(session)
	second, err := app.Update(first, app.SessionNote(session))
	if err != nil {
		t.Fatal(err)
	}
	if second != first {
		t.Errorf("an unchanged session rewrote its note:\n%s\n---\n%s", first, second)
	}
}

// A title cappy predicted is said to be its reading, under the heading it
// names; a title the agent recorded says nothing of the kind.
func TestASessionNoteSaysAnInferredTitleIsCappysReading(t *testing.T) {
	inferred := app.RenderSession(app.Session{Title: "Fix the build", TitleInferred: true})
	if !strings.Contains(inferred, "# Fix the build\n\n_title inferred: mario's reading") {
		t.Errorf("an inferred title is not said to be one:\n%s", inferred)
	}
	if recorded := app.RenderSession(app.Session{Title: "Fix the build"}); strings.Contains(recorded, "inferred") {
		t.Errorf("a recorded title is said to be inferred:\n%s", recorded)
	}
}
