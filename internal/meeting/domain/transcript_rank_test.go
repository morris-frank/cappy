package domain_test

import (
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/meeting/domain"
)

var rankDay = time.Date(2026, 10, 27, 9, 0, 0, 0, time.UTC)

// capturedAt is when custody took a capture, the ranking's tie-break.
func capturedAt(at time.Time) func(*domain.Capture) {
	return func(c *domain.Capture) { c.CapturedAt = at }
}

// said gives a transcript one turn of its own words, so a test can tell
// whose words the meeting carries.
func said(words string) func(*domain.Capture) {
	return func(c *domain.Capture) { c.Utterances = []domain.Utterance{{Speaker: "Ada", Text: words}} }
}

func jamieOf(hash string, opts ...func(*domain.Capture)) domain.Capture {
	base := []func(*domain.Capture){intake("jamie-" + hash), at(rankDay, domain.DatePrecisionDateTime), func(c *domain.Capture) {
		c.SourceKind, c.MediaType = "jamie", "application/json"
	}}
	return capture(hash, append(base, opts...)...)
}

func filedFile(hash string, opts ...func(*domain.Capture)) domain.Capture {
	return granular(hash, append([]func(*domain.Capture){unkeyed, intake("filed-" + hash)}, opts...)...)
}

// One meeting holding several transcripts reads one of them, by the fixed
// source ranking — Teams, Jamie, Granular's live captions, any other filing —
// and the earliest capture where the ranking ties; whichever bytes sort first,
// and whichever arrived first across sources. Every other transcript is a
// listed non-canonical part, and none of its words reach the meeting.
func TestTheCanonicalTranscriptIsChosenByTheSourceRanking(t *testing.T) {
	earlier, later := capturedAt(rankDay.Add(time.Hour)), capturedAt(rankDay.Add(2*time.Hour))
	for _, tc := range []struct {
		name      string
		captures  []domain.Capture
		overrides []domain.Override
		want      string
	}{
		{
			name:      "Jamie over Granular",
			captures:  []domain.Capture{granular("00", earlier, said("granular")), jamieOf("ff", later, said("jamie"))},
			overrides: []domain.Override{filedOn("00", "2026-10-27"), override(domain.OverrideLink, anchors("sha256:00", "sha256:ff"))},
			want:      "jamie-ff",
		},
		{
			name:      "Jamie over a Granular filing with no key",
			captures:  []domain.Capture{granular("00", unkeyed, earlier, said("granular")), jamieOf("ff", later, said("jamie"))},
			overrides: []domain.Override{filedOn("00", "2026-10-27"), override(domain.OverrideLink, anchors("sha256:00", "sha256:ff"))},
			want:      "jamie-ff",
		},
		{
			name:      "Teams over Granular",
			captures:  []domain.Capture{granular("00", earlier, said("granular")), withOpts(teamsOf("ff", "call-1", rankDay), later, said("teams"))},
			overrides: []domain.Override{filedOn("00", "2026-10-27")},
			want:      "teams-ff",
		},
		{
			name:      "Teams over Jamie",
			captures:  []domain.Capture{jamieOf("00", earlier, said("jamie")), withOpts(teamsOf("ff", "call-1", rankDay), later, said("teams"))},
			overrides: []domain.Override{override(domain.OverrideLink, anchors("sha256:00", "sha256:ff"))},
			want:      "teams-ff",
		},
		{
			name:      "Granular over another filing",
			captures:  []domain.Capture{filedFile("00", earlier, said("filed")), granular("ff", later, said("granular"))},
			overrides: []domain.Override{filedOn("00", "2026-10-27"), filedOn("ff", "2026-10-27"), override(domain.OverrideLink, anchors("sha256:00", "sha256:ff"))},
			want:      "granular-ff",
		},
		{
			name:      "words over an earlier empty capture",
			captures:  []domain.Capture{jamieOf("00", earlier), jamieOf("ff", later, said("refetched"))},
			overrides: []domain.Override{override(domain.OverrideLink, anchors("sha256:00", "sha256:ff"))},
			want:      "jamie-ff",
		},
		{
			name:      "the earliest capture where sources tie",
			captures:  []domain.Capture{jamieOf("00", later, said("revised")), jamieOf("ff", earlier, said("first"))},
			overrides: []domain.Override{override(domain.OverrideLink, anchors("sha256:00", "sha256:ff"))},
			want:      "jamie-ff",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			captures := tc.captures
			meetings := domain.Assemble(captures, tc.overrides, berlin)
			if len(meetings) != 1 {
				t.Fatalf("got %d meetings, want one", len(meetings))
			}
			m := meetings[0]
			canonical, ok := m.CanonicalPart(domain.KindTranscript)
			if !ok || canonical.IntakeID != tc.want {
				t.Fatalf("canonical transcript = %+v, want %s; parts %+v", canonical, tc.want, m.Parts)
			}
			if len(m.Parts) != len(captures) {
				t.Fatalf("Parts = %+v, want every transcript listed", m.Parts)
			}
			for _, part := range m.Parts {
				if part.IntakeID != tc.want && part.Canonical {
					t.Errorf("%s is canonical too", part.IntakeID)
				}
			}
			var words []string
			for _, c := range captures {
				if c.IntakeID == tc.want {
					words = append(words, c.Utterances[0].Text)
				}
			}
			if len(m.Utterances) != 1 || m.Utterances[0].Text != words[0] {
				t.Errorf("Utterances = %+v, want the canonical transcript's alone, %q", m.Utterances, words[0])
			}
		})
	}
}

func withOpts(c domain.Capture, opts ...func(*domain.Capture)) domain.Capture {
	for _, opt := range opts {
		opt(&c)
	}
	return c
}
