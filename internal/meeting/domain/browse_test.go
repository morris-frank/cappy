package domain_test

import (
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/meeting/domain"
)

// titled names a capture, which is what its browse row is labelled by.
func titled(title string) func(*domain.Capture) {
	return func(c *domain.Capture) { c.Title = title }
}

// corpus is three meetings on three dates, which is the smallest set where
// "fewer rows on the next keystroke" is observable.
func corpus() []domain.IndexRow {
	return domain.Index([]domain.StoredMeeting{
		document("1a", 2, capture("aa", titled("Weekly standup"), func(c *domain.Capture) {
			c.Participants = []domain.Participant{{DisplayName: "Ada Lovelace", Handle: "ada@example.test"}}
		})),
		document("2b", 2, capture("bb", titled("Soil panel review"), at(
			capture("bb").OccurredAt.AddDate(0, 0, 1), domain.DatePrecisionDateTime))),
		document("3c", 2, capture("cc", titled("Vendor call"), at(
			capture("cc").OccurredAt.AddDate(0, 0, 2), domain.DatePrecisionDateTime))),
	}, nil)
}

// spoke states a roster of speakers, which is what a source asserts about who
// talked — a different claim from who was invited.
func spoke(names ...string) func(*domain.Capture) {
	return func(c *domain.Capture) { c.Speakers = names }
}

// dates is the corpus's own order, read off the rows.
func dates(rows []domain.IndexRow) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.Meeting.Date)
	}
	return out
}

// What a reader opens the corpus on. The index emits its rows oldest first
// because that is how a file is written; a person looking for a meeting is
// looking for a recent one.
func TestABrowseListOpensNewestFirst(t *testing.T) {
	rows := domain.Sort(corpus(), domain.OrderNewest)

	got := dates(rows)
	for i := 1; i < len(got); i++ {
		if got[i-1] < got[i] {
			t.Fatalf("the list is not newest first: %v", got)
		}
	}
	if len(got) != 3 {
		t.Errorf("sorting changed the row count to %d", len(got))
	}
}

// An undated meeting is at the top rather than the bottom. It has no position
// on a timeline at all, so the bottom would be a claim that it is the oldest
// thing in the corpus — and it is the one row here that needs a person.
func TestAnUndatedMeetingIsAtTheTopAndNotTheBottom(t *testing.T) {
	undated := document("4d", 2, capture("dd", titled("Undated import"), func(c *domain.Capture) {
		c.OccurredAt, c.OccurredAtSource, c.OccurredAtPrecision = time.Time{}, "", ""
	}))
	rows := domain.Sort(domain.Index([]domain.StoredMeeting{undated}, nil), domain.OrderNewest)
	all := domain.Sort(append(corpus(), rows...), domain.OrderNewest)

	if got := all[0].Meeting.Date; got != "" {
		t.Errorf("the first row is dated %q; the undated one is not at the top: %v", got, labels(all))
	}
}

// The second order: the meetings one person spoke in sit together, and the
// ones nobody is recorded as speaking in go last rather than sorting under the
// empty string.
func TestSortingBySpeakersGroupsTheCorpusByWhoSpoke(t *testing.T) {
	rows := domain.Index([]domain.StoredMeeting{
		document("1a", 2, capture("aa", titled("Vendor call"), spoke("Zia Quarry"))),
		document("2b", 2, capture("bb", titled("Weekly standup"), spoke("Ada Lovelace"))),
		document("3c", 2, capture("cc", titled("Silent import"))),
	}, nil)

	got := labels(domain.Sort(rows, domain.OrderSpeakers))

	if !strings.Contains(got[0], "Weekly standup") {
		t.Errorf("the alphabetically first speaker is not at the top: %v", got)
	}
	if !strings.Contains(got[1], "Vendor call") {
		t.Errorf("the second speaker is not second: %v", got)
	}
	if !strings.Contains(got[2], "Silent import") {
		t.Errorf("a meeting nobody spoke in is not last: %v", got)
	}
}

// Sort hands back its own slice. The rows are the projection and the
// projection has other readers in the same process, so a browser that sorted
// what it was handed would reorder what the caller still holds.
func TestSortLeavesTheCallersRowsAlone(t *testing.T) {
	rows := corpus()
	before := strings.Join(labels(rows), "|")

	domain.Sort(rows, domain.OrderNewest)

	if after := strings.Join(labels(rows), "|"); after != before {
		t.Errorf("the caller's rows were reordered:\nwas %s\nnow %s", before, after)
	}
}

// Who spoke and who was there are two claims, and the row draws the first.
// Participants is an invitation list, so a row drawn from it would say the
// same thing about every occurrence of a standing meeting.
func TestSpeakerLabelsAreWhoSpokeAndNotWhoWasThere(t *testing.T) {
	meeting := document("1a", 2, capture("aa", spoke("Grace Hopper"), func(c *domain.Capture) {
		c.Participants = []domain.Participant{{DisplayName: "Ada Lovelace"}}
		c.Utterances = []domain.Utterance{{Speaker: "Alan Turing", Text: "morning"}}
	})).Meeting

	got := meeting.SpeakerLabels()

	if want := []string{"Alan Turing", "Grace Hopper"}; strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("SpeakerLabels() = %v, want the stated speaker and the transcript's own %v", got, want)
	}
}
