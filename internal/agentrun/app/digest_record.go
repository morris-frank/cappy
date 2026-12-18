package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/provenance"
)

// DigestRecord is the task digest as kept: the finished tasks' recap and the
// open tasks' summary, composed together from one selection and written as
// one record, so the two never describe different moments.
type DigestRecord struct {
	Finished DigestSection `json:"finished"`
	Open     DigestSection `json:"open"`
	// InputHash is the selection's, over what the model was shown: the gate
	// a later pass compares before it asks again.
	InputHash  string    `json:"inputHash"`
	ComposedAt time.Time `json:"composedAt"`
}

// DigestSection is one half of the record. Tasks is how many it describes,
// so an empty Text over none reads as nothing to say, not as nothing said:
// a section with no tasks asks no model.
type DigestSection struct {
	Text       string           `json:"text"`
	Tasks      int              `json:"tasks"`
	Provenance provenance.Block `json:"provenance"`
}

// DigestStore keeps the one record. Read answers false, and no error, when
// none was ever written.
type DigestStore interface {
	Read() (DigestRecord, bool, error)
	Write(DigestRecord) error
}

// DigestModel writes the two texts. A decline is no text and a reason, never
// an error, as llm's TaskRecapper and TaskSummariser decline; the block is
// what the text is, filled with its inputs here.
type DigestModel interface {
	Recap(ctx context.Context, finished []FinishedTask) (text, declined string, block provenance.Block)
	Summarise(ctx context.Context, open []domain.SavedTask) (text, declined string, block provenance.Block)
}

// ComposeDigest keeps the digest current: it asks the model only when the
// selection's input hash differs from the kept record's, and writes a new
// record only when neither half declined. A decline keeps the last record and
// is returned as declined, for the caller to log; an unreadable last record
// is composed over, since nothing in it could be kept.
func ComposeDigest(ctx context.Context, store DigestStore, model DigestModel, digest Digest, now time.Time) (composed bool, declined string, err error) {
	finishedInputs, openInputs := finishedHashes(digest.Finished), openHashes(digest.Open)
	hash := contenthash.String(strings.Join(finishedInputs, "\n") + "\n--\n" + strings.Join(openInputs, "\n"))
	if last, ok, err := store.Read(); err == nil && ok && last.InputHash == hash {
		return false, "", nil
	}

	record := DigestRecord{InputHash: hash, ComposedAt: now}
	var reasons []string
	if len(digest.Finished) > 0 {
		text, why, block := model.Recap(ctx, digest.Finished)
		record.Finished, reasons = section(text, finishedInputs, block), appendReason(reasons, "the recap", why)
	}
	if len(digest.Open) > 0 {
		text, why, block := model.Summarise(ctx, digest.Open)
		record.Open, reasons = section(text, openInputs, block), appendReason(reasons, "the summary", why)
	}
	if len(reasons) > 0 {
		return false, strings.Join(reasons, "; "), nil
	}
	if err := store.Write(record); err != nil {
		return false, "", fmt.Errorf("agentrun: keep the task digest: %w", err)
	}
	return true, "", nil
}

func section(text string, inputs []string, block provenance.Block) DigestSection {
	block.Inputs = inputs
	return DigestSection{Text: text, Tasks: len(inputs), Provenance: block}
}

func appendReason(reasons []string, what, why string) []string {
	if why == "" {
		return reasons
	}
	return append(reasons, what+" declined: "+why)
}

// finishedHashes and openHashes are one hash per task over exactly what the
// model is shown of it, in the selection's order.
func finishedHashes(finished []FinishedTask) []string {
	hashes := make([]string, 0, len(finished))
	for _, f := range finished {
		hashes = append(hashes, contenthash.String(f.Task.Title+"\x00"+f.Task.Prompt+"\x00"+f.Task.PullRequest))
	}
	return hashes
}

func openHashes(open []domain.SavedTask) []string {
	hashes := make([]string, 0, len(open))
	for _, task := range open {
		hashes = append(hashes, contenthash.String(task.Title+"\x00"+task.Prompt))
	}
	return hashes
}
