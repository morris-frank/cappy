package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Summary is one reader's compacted reading of the documents MayRead grants
// them: derived custody, inferred by a model and never words any capture
// holds. Inputs cite what it was built over, so it can be checked against what
// the reader may open now; Inferred is stored so the object says what it is
// to anybody who reads it outside cappy.
//
// No schema under schemas/ yet, deliberately: the corpus defines the contract,
// and no summary has been written to copy as a fixture (the hosted
// summaries/ was empty on 2026-10-04), so a schema now would be the format
// guessed from this struct. The first real record, with app.Record's
// provenance block, brings one.
type Summary struct {
	Reader      string    `json:"reader"`
	Inferred    bool      `json:"inferred"`
	GeneratedAt time.Time `json:"generatedAt"`
	Inputs      []Input   `json:"inputs"`
	Text        string    `json:"text"`
}

// Input is one document a summary was built over: its locator, title and
// source as the reader's corpus named it, and the hash of the markdown sent.
type Input struct {
	Source  string `json:"source"`
	Title   string `json:"title"`
	Locator string `json:"locator"`
	Hash    string `json:"hash"`
}

// The budget a summary is built within: the whole message, and any one
// document's share of it. Cost guards, stated guesses rather than
// measurements, and the reason a summary is a compaction and not a reading of
// everything: what does not fit is not cited.
const (
	MaxSummaryInputChars    = 40000
	MaxSummaryDocumentChars = 4000
)

// Compact chooses, in the order handed over — the corpus's, newest meetings
// first — the documents a summary is built from, each cut to its share, until
// the budget is spent. It answers the inputs it cites and the message that
// carries exactly those.
func Compact(docs []Document) ([]Input, string) {
	var (
		inputs []Input
		b      strings.Builder
		spent  int
	)
	for _, doc := range docs {
		body := doc.Markdown
		if utf8.RuneCountInString(body) > MaxSummaryDocumentChars {
			body = string([]rune(body)[:MaxSummaryDocumentChars])
		}
		n := utf8.RuneCountInString(body)
		if spent+n > MaxSummaryInputChars {
			break
		}
		spent += n
		sum := sha256.Sum256([]byte(doc.Markdown))
		inputs = append(inputs, Input{Source: doc.Source, Title: doc.Title, Locator: doc.Locator, Hash: "sha256:" + hex.EncodeToString(sum[:])})
		fmt.Fprintf(&b, "=== %s · %s · %s\n%s\n\n", doc.Source, doc.Title, doc.Locator, body)
	}
	return inputs, b.String()
}

// SameInputs says two compactions cite the same documents at the same bytes,
// which is when a summary need not be asked for again.
func SameInputs(a, b []Input) bool { return slices.Equal(a, b) }

// VisibleTo is the rule serve shows a summary by: it is reader's own, marked
// inferred, and every document it cites is one reader may open now. A summary
// built over anything else — a meeting whose roster no longer carries them, or
// one it never did — is hidden whole rather than shown in part, because no
// sentence of it can be traced to the inputs that are still theirs.
func (s Summary) VisibleTo(reader string, readable []Document) bool {
	reader = strings.TrimSpace(reader)
	if reader == "" || !strings.EqualFold(strings.TrimSpace(s.Reader), reader) || !s.Inferred || len(s.Inputs) == 0 {
		return false
	}
	for _, input := range s.Inputs {
		if !slices.ContainsFunc(readable, func(doc Document) bool { return doc.Locator == input.Locator }) {
			return false
		}
	}
	return true
}
