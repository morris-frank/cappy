package note

// These tests are inside the package because the invariants they hold are
// between unexported things, and there is no honest way to observe them from
// outside.

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/provenance"
	publish "github.com/morris-frank/cappy/internal/publish/app"
)

// Every key the renderer writes has to be in cappy's territory, because that
// list is what okf uses to tell cappy's frontmatter from everybody else's. A key
// the renderer emits and the territory omits is read back as the operator's:
// preserved outside the seal, and then written a second time by the renderer
// that forgot it — a duplicated frontmatter key that cappy never converges on.
//
// Adding a field to document() and not to noteVocabulary is the whole failure
// mode, and it is silent, so it is a test rather than a comment. The territory
// is measured through publish rather than against noteVocabulary directly, so
// the keys publish adds to every note are held to the same rule.
func TestEveryKeyTheRendererWritesIsInTheVocabulary(t *testing.T) {
	// Every optional field filled in, so the rendered note carries the
	// renderer's whole vocabulary rather than the subset one meeting needs.
	full := domain.Meeting{
		Date:              "2026-08-04",
		OccurredAt:        time.Date(2026, 8, 4, 9, 30, 0, 0, time.UTC),
		Title:             "Every field at once",
		DateSource:        "source-provided",
		DatePrecision:     "datetime",
		Sources:           []string{"teams"},
		Participants:      []domain.Participant{{DisplayName: "Mara Fraser"}},
		Speakers:          []string{"Mara Fraser"},
		SeriesKey:         "a-series",
		SourceURL:         "https://example.invalid/meeting",
		Identities:        []string{"sha256:" + strings.Repeat("9", 64)},
		Utterances:        []domain.Utterance{{Speaker: "Mara Fraser", Text: "Words."}},
		SpeakerInferences: []domain.SpeakerInference{{Label: "Speaker 0", Name: "Mara Fraser", Rule: domain.InferredBySelfIntroduction}},
		Parts:             []domain.Part{{Kind: domain.KindTranscript, Canonical: true, ContentHash: "sha256:" + strings.Repeat("2", 64)}},
	}

	territory := publish.Territory(noteVocabulary)

	written := frontmatterKeys(t, Render(full, "sha256:"+strings.Repeat("1", 64)))
	if len(written) == 0 {
		t.Fatal("the rendered note carried no frontmatter at all")
	}

	for _, key := range written {
		if !contains(territory, key) {
			t.Errorf("the renderer writes %q, which the territory omits: okf would read it back as the operator's", key)
		}
	}

	// And the other way round, so a key that stops being written does not sit in
	// the list claiming territory nothing occupies. Provenance's keys are
	// publish's in every note, and a meeting fills only its claim and inputs:
	// the rest would move the note with every build (contract.Provenance).
	for _, key := range territory {
		if contains(provenance.Keys, key) && key != "marioClaim" && key != "marioInputs" {
			continue
		}
		if !contains(written, key) {
			t.Errorf("the territory claims %q, which the renderer never writes", key)
		}
	}
}

// The other half of the same shape, one layer down: publish reports five
// outcomes and this context has a word for each of them.
//
// A value added to publish and not to the map here would be reported as an
// error at the moment a real publication produced it, which is safe but late —
// it makes a working refresh fail against a store that grew a new answer. The
// map is small, the check is a loop, and the failure it prevents is somebody
// else's change breaking this context in production rather than in the gate.
func TestEveryPublishOutcomeHasAMeetingWord(t *testing.T) {
	for _, outcome := range publish.Outcomes() {
		word, ok := outcomes[outcome]
		if !ok {
			t.Errorf("publish reports %q and this context has no word for it", outcome)
			continue
		}
		if word == "" {
			t.Errorf("publish's %q maps to the empty outcome", outcome)
		}
	}

	// And no word for an outcome publish does not have, which would be a claim
	// about a note nothing can produce.
	for outcome := range outcomes {
		if !slices.Contains(publish.Outcomes(), outcome) {
			t.Errorf("the map names %q, which publish does not report", outcome)
		}
	}
}

// frontmatterKeys reads the top-level keys out of a rendered note's leading
// block, in order.
func frontmatterKeys(t *testing.T, note string) []string {
	t.Helper()

	const open = "---\n"
	if !strings.HasPrefix(note, open) {
		t.Fatalf("note has no frontmatter block:\n%s", note)
	}
	rest := note[len(open):]
	end := strings.Index(rest, "\n---")
	if end < 0 {
		t.Fatalf("note's frontmatter block is never closed:\n%s", note)
	}

	var keys []string
	for _, line := range strings.Split(rest[:end], "\n") {
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "-") {
			continue
		}
		if key, _, ok := strings.Cut(line, ":"); ok {
			keys = append(keys, key)
		}
	}
	return keys
}

func contains(haystack []string, needle string) bool {
	for _, straw := range haystack {
		if straw == needle {
			return true
		}
	}
	return false
}
