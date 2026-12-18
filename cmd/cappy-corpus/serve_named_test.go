package main

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/web"
)

// A transcript Granular files live posts no meeting key, the call's
// participants and its origin; the meeting it becomes names nobody by
// handle, so it drew 0 attendees and nothing of who was there. The people the
// filer named are read back from the proposal recorded beside the capture
// and said beside the names the transcript gives, never as attendees: the
// attendee list stays empty, so the filing still grants nobody anything.
func TestServeDrawsTheParticipantsAKeylessFilerNamedAsTheirNamingNotAsAttendees(t *testing.T) {
	root := clitest.IsolatedStore(t)
	t.Setenv(envVaultDir, t.TempDir())
	path := filepath.Join(t.TempDir(), "call.txt")
	if err := os.WriteFile(path, []byte("Robin Ames: the north field\nSam Ode: is wet\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Granular's post: no key, and nothing a model proposed.
	proposed := meetingapp.TranscriptProposal{Detected: "unknown", Declined: "no OpenRouter key"}
	confirmed := meetingapp.TranscriptProposal{Participants: []string{"Robin Ames", "Sam Ode"}, Date: "2026-10-27", Origin: "teams"}
	if said := proposingIntake(root, "").fileFile(t, path, proposed, confirmed); !strings.HasPrefix(said, "filed ") {
		t.Fatalf("file said %q, want it filed", said)
	}
	rows := projectedRows(t, root)
	if len(rows) != 1 {
		t.Fatalf("index = %v, want the one meeting", rows)
	}
	if participants, _ := rows[0]["participants"].([]any); len(participants) != 0 {
		t.Errorf("the meeting's attendee list is %v, want none: a filer's naming grants nothing", participants)
	}
	meeting, _ := rows[0]["meetingHash"].(string)

	t.Setenv(envAPIOperator, "ada@acme.example")
	addr := startServeWith(t, corpusServeOptions{operator: true})
	status, _, page := pageGet(t, addr, "/show?locator="+meeting, "")
	if status != http.StatusOK {
		t.Fatalf("show = %d:\n%s", status, page)
	}
	for _, want := range []string{
		// Each is a tag at the strength the transcript gives them, the
		// filer's naming said beside it, linking to the meetings naming them.
		`<a class="person ev-heard" style="--who:` + string(web.SpeakerColour("Robin Ames")) + `" href="meetings?participant=Robin%20Ames"`,
		`A speaker&#39;s name in the transcript, matched to nobody; also named by the filer: </span>Robin Ames</a>`,
		`A speaker&#39;s name in the transcript, matched to nobody; also named by the filer: </span>Sam Ode</a>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the meeting's page does not draw %q:\n%s", want, page)
		}
	}
	if strings.Contains(page, `class="person ev-attendee"`) {
		t.Errorf("the filer's naming is drawn as attendees:\n%s", page)
	}
}
