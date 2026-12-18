package app

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/provenance"
)

var (
	teamsVersion = HeldCapture{Key: "intake/teams/call.vtt", Source: "teams", Kind: "transcript", ContentHash: "sha256:teams", CapturedAt: time.Date(2026, 11, 3, 10, 5, 0, 0, time.UTC)}
	jamieVersion = HeldCapture{Key: "intake/jamie/call.json", Source: "jamie", Kind: "transcript", ContentHash: "sha256:jamie", CapturedAt: time.Date(2026, 11, 3, 10, 9, 0, 0, time.UTC)}
)

// The package for two versions asks for them to be reconciled, preferring
// agreement and flagging disagreement, and holds each verbatim under a
// heading naming its source, its filer and when it was captured.
func TestThePromptOfSeveralVersionsAsksForThemReconciled(t *testing.T) {
	got := meetingPrompt("standup", "sha256:m", []meetingVersion{
		{Capture: teamsVersion, Text: "WEBVTT\n\nAda: nitrogen is up\n"},
		{Capture: jamieVersion, Text: `{"transcript":"Ada: nitrogen is up"}`},
	})
	want := "These are 2 versions of the same meeting from different recorders; reconcile them into one faithful transcript, preferring agreement across versions, and flag passages where they disagree.\n" +
		"\nMeeting: standup\nLocator: sha256:m\n" +
		"\n## Version 1: Teams · filer not recorded · captured 2026-11-03 10:05 UTC\n\nContent hash: sha256:teams\n\nWEBVTT\n\nAda: nitrogen is up\n" +
		"\n## Version 2: " + (Entry{Source: "jamie"}).SourceLabel() + " · filer not recorded · captured 2026-11-03 10:09 UTC\n\nContent hash: sha256:jamie\n\n" + `{"transcript":"Ada: nitrogen is up"}` + "\n"
	if got != want {
		t.Errorf("the package is\n%s\nwant\n%s", got, want)
	}
}

// One version is still a package, its instruction said for one, and what
// custody never recorded is said so rather than supplied.
func TestThePromptOfOneVersionSaysItIsOne(t *testing.T) {
	got := meetingPrompt("", "sha256:m", []meetingVersion{{Capture: HeldCapture{Kind: "transcript"}, Absent: "its bytes are not held here"}})
	for _, want := range []string{
		"This is 1 version of a meeting, from one recorder; render it as one faithful transcript, and flag passages that look garbled or uncertain.\n",
		"Meeting: Untitled meeting\n",
		"## Version 1: source not recorded · filer not recorded · captured time not recorded\n\nContent hash: not recorded\n\n(its bytes are not held here)\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the package lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "These are") || strings.Contains(got, "Version 2") {
		t.Errorf("one version is said as several:\n%s", got)
	}
}

// wordsCustody is heldCaptures whose captures answer bytes as a stream.
type wordsCustody struct {
	heldCaptures
	words map[string]Media
}

func (c wordsCustody) Media(_ context.Context, key string) (Media, bool, error) {
	m, ok := c.words[key]
	return m, ok, nil
}

// /prompt serves a meeting's package over the transcripts custody answers
// the reader, and no recording; the meeting's page offers it as a link
// page.js copies, and a meeting with no transcript offers none.
func TestTheMeetingOffersItsVersionsAsAPrompt(t *testing.T) {
	recording := HeldCapture{Key: "intake/teams/call.mp4", Source: "teams", Kind: "recording", ContentHash: "sha256:rec"}
	docx := HeldCapture{Key: "intake/local-file/call.docx", Source: "local-file", Kind: "transcript", ContentHash: "sha256:docx", CapturedAt: time.Date(2026, 11, 3, 11, 0, 0, 0, time.UTC)}
	custody := wordsCustody{
		heldCaptures: heldCaptures{teamsVersion, jamieVersion, recording, docx},
		words: map[string]Media{
			teamsVersion.Key: held("text/vtt", "WEBVTT\n\nAda: nitrogen is up\n"),
			jamieVersion.Key: held("application/json", `{"transcript":"Ada: nitrogen is up"}`),
			recording.Key:    held("video/mp4", "0123"),
			docx.Key:         held("application/vnd.openxmlformats-officedocument.wordprocessingml.document", "PK"),
		},
	}
	doc := standup(&Metadata{Claim: provenance.Derived, Inputs: []string{"sha256:teams", "sha256:jamie", "sha256:rec", "sha256:docx", "sha256:unreadable"}})
	page := NewPage(NewAnswers(&fakeCorpus{docs: []Document{doc}}, custody), nil)

	rec := getAs(t, page, "", "/prompt?locator=sha256:m")
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("status %d, %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	got := rec.Body.String()
	for _, want := range []string{
		"These are 3 versions of the same meeting",
		"## Version 1: Teams", "WEBVTT\n\nAda: nitrogen is up\n",
		"## Version 2: ", `{"transcript":"Ada: nitrogen is up"}`,
		"## Version 3: ", "(held as application/vnd.openxmlformats-officedocument.wordprocessingml.document, not as text; download it from the meeting's page)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the package lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "0123") || strings.Contains(got, "Version 4") {
		t.Errorf("the package holds the recording:\n%s", got)
	}

	body, _ := showMeeting(t, doc, custody)
	if !strings.Contains(body, `<a class="action copy-prompt" href="/prompt?locator=sha256%3am" data-copy-from`) || !strings.Contains(body, "Copy as prompt</a>") {
		t.Errorf("the meeting offers no Copy as prompt:\n%s", body)
	}

	bare := standup(&Metadata{Claim: provenance.Derived, Inputs: []string{"sha256:rec"}})
	if body, _ := showMeeting(t, bare, custody); strings.Contains(body, "copy-prompt") {
		t.Errorf("a meeting with no transcript offers Copy as prompt")
	}
	page = NewPage(NewAnswers(&fakeCorpus{docs: []Document{bare}}, custody), nil)
	if rec := getAs(t, page, "", "/prompt?locator=sha256:m"); rec.Code != http.StatusNotFound {
		t.Errorf("a meeting with no transcript answers %d", rec.Code)
	}
	if rec := getAs(t, page, "", "/prompt?locator=sha256:nothing"); rec.Code != http.StatusNotFound {
		t.Errorf("an unknown meeting answers %d", rec.Code)
	}
}
