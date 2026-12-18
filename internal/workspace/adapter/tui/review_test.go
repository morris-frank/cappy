package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// stubReviewer stands in for the one thing the board starts that it does not
// hold: an agent, running somewhere else, for minutes.
type stubReviewer struct {
	repo  string
	pr    domain.PullRequest
	calls int
	err   error
}

func (r *stubReviewer) Review(repoPath string, pr domain.PullRequest) error {
	r.calls++
	r.repo, r.pr = repoPath, pr
	return r.err
}

// reviewable builds the fixture board wired to review, which is the one
// configuration in which v does anything.
func reviewable(reviewer ReviewStarter) *Model {
	return New(stubSource{}, onRepos,
		WithBoard(fixture()),
		WithClock(func() time.Time { return now }),
		WithSize(100, 32),
		WithReviewStarter(reviewer),
	)
}

// selectPullRequest puts the cursor on the remote pull request row for number,
// through the find prompt an operator would use to get there.
func selectPullRequest(t *testing.T, m *Model, number string) {
	t.Helper()

	press(m, "/")
	for _, digit := range strings.Split(number, "") {
		press(m, digit)
	}
	press(m, "enter")

	row, ok := m.selected()
	if !ok || rowPullRequestOf(row) == nil {
		t.Fatalf("no row carrying a pull request for %q", number)
	}
}

// The first act. v starts nothing — it asks, and the question names the pull
// request, because which pull request is the whole of what the operator is
// checking before an agent is pointed at it.
func TestRAsksBeforeReviewingAndNamesThePullRequest(t *testing.T) {
	t.Parallel()
	reviewer := &stubReviewer{}
	m := reviewable(reviewer)

	selectPullRequest(t, m, "221")
	key(m, "v")

	if reviewer.calls != 0 {
		t.Fatal("an agent was started on the first keystroke")
	}
	if got := frame(m); !strings.Contains(got, "review #221?") {
		t.Errorf("the confirmation did not name the pull request:\n%s", got)
	}
}

// The second act, answered. The review reaches the adapter with the row's own
// repository and pull request, and the board stays up: a review is minutes of
// somebody else's process, so there is nothing to hand back and no reason to
// stop drawing the workspace.
func TestTheConfirmedReviewReachesTheAdapterAndTheBoardStaysUp(t *testing.T) {
	t.Parallel()
	reviewer := &stubReviewer{}
	m := reviewable(reviewer)

	selectPullRequest(t, m, "221")
	key(m, "v")
	model, cmd := m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})

	if reviewer.calls != 1 {
		t.Fatalf("started %d reviews, want 1", reviewer.calls)
	}
	if reviewer.repo != "/code/acme-example/mario" || reviewer.pr.Number != 221 {
		t.Errorf("reviewed #%d in %q, want the selected row's own", reviewer.pr.Number, reviewer.repo)
	}
	if len(answers(t, cmd)) != 0 {
		t.Error("the board ended or refreshed on a launch whose outcome it cannot see")
	}
	if model != tea.Model(m) {
		t.Error("the board was replaced rather than left standing")
	}
	if m.Declined() {
		t.Error("a review that went ahead still reports a decline")
	}
	if got := frame(m); !strings.Contains(got, "reviewing #221") {
		t.Errorf("the board never said it had started anything:\n%s", got)
	}
}

// Declining starts nothing, leaves the board standing, and is the command's
// outcome: exit 3 reaches the operator through Declined, exactly as a declined
// removal does.
func TestDecliningStartsNoReviewAndIsTheCommandsOutcome(t *testing.T) {
	t.Parallel()
	reviewer := &stubReviewer{}
	m := reviewable(reviewer)

	selectPullRequest(t, m, "221")
	key(m, "v")
	key(m, "n")

	if reviewer.calls != 0 {
		t.Fatal("a declined review still started an agent")
	}
	if !m.Declined() {
		t.Error("the decline is not the command's outcome")
	}
	if m.confirming.open() {
		t.Error("the confirmation is still open after an answer")
	}
	if got := frame(m); strings.Contains(got, "review #221?") {
		t.Errorf("the question is still on the footer:\n%s", got)
	}
}

// Any key but y is a decline, because the safe answer is the one a mistyped
// keystroke gives — and this key starts a process that talks to GitHub.
func TestOnlyYStartsAReview(t *testing.T) {
	t.Parallel()
	for _, k := range []string{"n", "esc", "q", "j"} {
		reviewer := &stubReviewer{}
		m := reviewable(reviewer)

		selectPullRequest(t, m, "221")
		key(m, "v")
		m.Update(tea.KeyPressMsg{Code: []rune(k)[0], Text: k})

		if reviewer.calls != 0 {
			t.Errorf("%q started a review", k)
		}
		if !m.Declined() {
			t.Errorf("%q was not read as a decline", k)
		}
	}
}

// A branch checked out here with a pull request on it is the operator's own
// work, and it is a pull request: the key is o's rule and not a narrower one.
func TestRAppliesToABranchsOwnPullRequestToo(t *testing.T) {
	t.Parallel()
	reviewer := &stubReviewer{}
	m := reviewable(reviewer)

	selectBranch(t, m, "meetings-index")
	key(m, "v")
	m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})

	if reviewer.calls != 1 || reviewer.pr.Number != 218 {
		t.Errorf("started %d reviews of #%d, want one of #218", reviewer.calls, reviewer.pr.Number)
	}
}

// A row with no pull request has nothing to review, and the key is silent
// rather than asking a question with no subject.
func TestRIsSilentOnARowWithNoPullRequest(t *testing.T) {
	t.Parallel()
	reviewer := &stubReviewer{}
	m := reviewable(reviewer)

	key(m, "a") // object-store is tidy, which the default hides
	selectBranch(t, m, "object-store")
	key(m, "v")

	if m.confirming.open() || reviewer.calls != 0 {
		t.Errorf("asked about %+v and started %d reviews", m.confirming, reviewer.calls)
	}
}

// A launch that failed leaves the board up and says so where m.err already
// draws, exactly as a failed removal does.
func TestAFailedReviewIsReportedOnTheBoard(t *testing.T) {
	t.Parallel()
	reviewer := &stubReviewer{err: errors.New("no agent on PATH")}
	m := reviewable(reviewer)

	selectPullRequest(t, m, "221")
	key(m, "v")
	m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})

	if !strings.Contains(frame(m), "no agent on PATH") {
		t.Errorf("the failure never reached the footer:\n%s", frame(m))
	}
	if m.Declined() {
		t.Error("a failure was recorded as a decline")
	}
}

// The board starts no agent until something is wired in to start one, and the
// row does not offer what the board cannot do.
func TestRDoesNothingWithNoReviewerWired(t *testing.T) {
	t.Parallel()
	m := New(stubSource{}, onRepos,
		WithBoard(fixture()),
		WithClock(func() time.Time { return now }),
		WithSize(100, 32),
	)

	selectPullRequest(t, m, "221")
	key(m, "v")

	if m.confirming.open() || m.err != nil {
		t.Errorf("asked about %+v, err %v, want neither", m.confirming, m.err)
	}
	if got := frame(m); strings.Contains(got, "R reviews it") {
		t.Errorf("a board that cannot review offered to:\n%s", got)
	}
}
