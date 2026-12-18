package app

import "github.com/morris-frank/cappy/internal/runlog/domain"

// The words every surface says a run's outcome in: the terminal's run log,
// chat's /list, and the board's runs and loop lines. A closed set, owned here
// because the outcome is the run log's, so no surface spells "ok" as "ended"
// or shows a stored word nobody chose. theme.Glyphs holds a mark per word, and
// cmd/cappy-worker's tests hold every surface to this list.
const (
	WordOK      = "ok"
	WordFailed  = "failed"
	WordUnknown = "unknown"
)

// RunWords is the whole set, in the order a legend would list it.
func RunWords() []string { return []string{WordOK, WordFailed, WordUnknown} }

// StatusWord is the word for a recorded status. A status this log does not
// know is unknown rather than echoed, so the set stays closed.
func StatusWord(recorded string) string {
	switch domain.RunStatus(recorded) {
	case domain.RunStatusCompleted:
		return WordOK
	case domain.RunStatusFailed:
		return WordFailed
	default:
		return WordUnknown
	}
}

// OutcomeWord is the word for a run a surface knows only as failed or not.
func OutcomeWord(failed bool) string {
	if failed {
		return WordFailed
	}
	return WordOK
}
