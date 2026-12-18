package vtt_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/transform/vtt"
)

// goldenUtterance is the on-disk shape of testdata/vtt/teams.utterances.json.
// Durations are milliseconds because a golden file should be readable by a
// human diffing it, and Go's "3.378s" spelling is not a stable interchange form.
type goldenUtterance struct {
	Speaker string `json:"speaker"`
	Text    string `json:"text"`
	StartMs int64  `json:"startMs"`
	EndMs   int64  `json:"endMs"`
}

// TestParseGolden is the lane's acceptance: a Teams transcript becomes exactly
// these utterances. The fixture is synthesized rather than a real transcript —
// the content is invented — but every quirk in it was taken from the 81 real
// Teams transcripts on the author's machine: CRLF endings, `<v Name>` tags,
// and cues that overlap because two people spoke at once.
func TestParseGolden(t *testing.T) {
	got, err := vtt.Parse(readFixture(t, "teams.vtt"))
	if err != nil {
		t.Fatalf("Parse() error = %v, want nil", err)
	}

	var want []goldenUtterance
	if err := json.Unmarshal([]byte(readFixture(t, "teams.utterances.json")), &want); err != nil {
		t.Fatalf("decode golden: %v", err)
	}

	if len(got) != len(want) {
		t.Fatalf("Parse() returned %d utterances, want %d:\n%v", len(got), len(want), got)
	}
	for i, w := range want {
		g := got[i]
		if g.Speaker != w.Speaker || g.Text != w.Text ||
			g.Start != time.Duration(w.StartMs)*time.Millisecond ||
			g.End != time.Duration(w.EndMs)*time.Millisecond {
			t.Errorf("utterance %d = %+v, want %+v", i, g, w)
		}
	}
}

// The overlap is worth asserting on its own: it is what makes utterances a
// sequence of cues rather than a partition of the meeting's duration, and a
// downstream renderer that assumed disjoint turns would still pass every other
// check here.
func TestParseKeepsOverlappingCues(t *testing.T) {
	got, err := vtt.Parse(readFixture(t, "teams.vtt"))
	if err != nil {
		t.Fatalf("Parse() error = %v, want nil", err)
	}
	if got[2].Start <= got[1].Start || got[2].Start >= got[1].End {
		t.Fatalf("fixture no longer contains an overlapping cue pair: %v then %v", got[1], got[2])
	}
}

// Without this, .gitattributes' `testdata/vtt/*.vtt -text` exemption is
// unenforced: Parse normalizes CRLF before doing anything else, so a fixture
// silently converted to LF would leave every other test in this file green
// while no longer being a transcript Teams could have sent.
func TestFixtureKeepsTheCRLFTeamsSends(t *testing.T) {
	if !strings.Contains(readFixture(t, "teams.vtt"), "\r\n") {
		t.Error("testdata/vtt/teams.vtt has been normalized to LF; Teams sends CRLF")
	}
}

func TestParseRejectsNonWebVTT(t *testing.T) {
	// What Graph's content endpoint actually answers with when a transcript has
	// expired: a JSON error body, HTTP 404. A permissive parser would turn this
	// into a meeting with no utterances and publish it.
	body := `{"error":{"code":"NotFound","message":"The transcript does not exist."}}`

	if _, err := vtt.Parse(body); !errors.Is(err, vtt.ErrNotWebVTT) {
		t.Errorf("Parse(json error body) error = %v, want ErrNotWebVTT", err)
	}
}

// A real record, and the reason the signature check is not a prefix match.
//
// One transcript in the Acme tenant arrives from Graph with a single stray
// backtick ahead of the signature -- 0x60, then a well-formed WEBVTT file. It is
// not local damage: `cappy-corpus meetings --on-changed=capture` refetched it and the
// bytes hashed identical to what was already stored, so this is what Microsoft
// serves. Teams' own Recap will not display that meeting's transcript at all,
// and the .vtt is not a file in anybody's OneDrive, so cappy's copy is the only
// readable one there is. Refusing it loses the meeting.
//
// The first sixteen bytes below are the real ones. The cue is representative
// rather than copied: the transcript's content is a team stand-up.
func TestParseAcceptsAStrayByteAheadOfTheSignature(t *testing.T) {
	got, err := vtt.Parse("`WEBVTT\r\n\r\n00:02:14.100 --> 00:02:16.900\r\n<v Ada>Morning all.</v>\r\n")
	if err != nil {
		t.Fatalf("Parse() error = %v, want nil", err)
	}
	if len(got) != 1 || got[0].Speaker != "Ada" {
		t.Errorf("Parse(backtick then signature) = %+v, want one cue from Ada", got)
	}
}

// The widening must not reach the case ErrNotWebVTT exists for, and "not on the
// first line" was not enough to keep it out: a Graph JSON error body is one
// line, so the first row below reached the parser as a valid empty transcript
// and would have been published as a meeting nobody spoke in.
//
// Each row is a body that names WEBVTT and is not one.
func TestParseRejectsABodyThatOnlyMentionsTheSignature(t *testing.T) {
	for _, body := range []string{
		`{"error":{"code":"itemNotFound","message":"WEBVTT content unavailable"}}`,
		`<html><body>Sorry, WEBVTT is unavailable.</body></html>`,
		"<html><body>\nSorry, WEBVTT is unavailable.\n</body></html>",
	} {
		if _, err := vtt.Parse(body); !errors.Is(err, vtt.ErrNotWebVTT) {
			t.Errorf("Parse(%s) error = %v, want ErrNotWebVTT", body, err)
		}
	}
}

func TestParseAcceptsAnEmptyTranscript(t *testing.T) {
	got, err := vtt.Parse("WEBVTT\r\n\r\n")
	if err != nil {
		t.Fatalf("Parse() error = %v, want nil", err)
	}
	if len(got) != 0 {
		t.Errorf("Parse(header only) = %v, want no utterances", got)
	}
}

func TestParseAcceptsATwoComponentTimestamp(t *testing.T) {
	got, err := vtt.Parse("WEBVTT\n\n01:02.500 --> 01:04.000\n<v Ada>Short form.</v>\n")
	if err != nil {
		t.Fatalf("Parse() error = %v, want nil", err)
	}
	if len(got) != 1 || got[0].Start != 62500*time.Millisecond || got[0].End != 64*time.Second {
		t.Errorf("Parse(mm:ss.mmm) = %+v, want one cue at 1m2.5s-1m4s", got)
	}
}

func readFixture(t *testing.T, name string) string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "vtt", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return string(data)
}
