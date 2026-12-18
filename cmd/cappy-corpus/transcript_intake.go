package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	llmapp "github.com/morris-frank/cappy/internal/llm/app"
	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/secrets"
)

// transcriptIntake is serve's page's transcript form: readTranscript decides whether a file can be filed, the shown meeting's
// captures supply its key, and the llm context proposes the rest.
// Filing is attachTranscript under a key, and fileUnheldTranscript without one.
type transcriptIntake struct {
	data objectstore.Store
	// proposer is nil where no OpenRouter key resolved, and noKey says why:
	// every proposal is then declined and the fields are the operator's.
	proposer *llmapp.TranscriptProposer
	noKey    error
}

func newTranscriptIntake(data objectstore.Store) transcriptIntake {
	apiKey, err := secrets.Resolve(openrouterCredentialNames...)
	if err != nil {
		return transcriptIntake{data: data, noKey: err}
	}
	return transcriptIntake{data: data, proposer: llmapp.NewTranscriptProposer(newCompleter(apiKey))}
}

// propose reads bytes serve's page holds and proposes, writing nothing; name
// says which format they are, as a file's does. Bytes attach could not file
// are refused before a model is asked about them. A huddle's date is its
// header's, read and not inferred.
func (t transcriptIntake) propose(ctx context.Context, name string, body []byte, parts []string) meetingapp.TranscriptProposal {
	read, err := readTranscript(name, body, time.Now().UTC())
	if err != nil {
		return meetingapp.TranscriptProposal{Refused: err.Error()}
	}

	proposal := meetingapp.TranscriptProposal{
		Detected: "read as " + read.format,
		Key:      t.keyOf(ctx, parts),
	}
	if t.proposer == nil {
		proposal.Declined = fmt.Sprint(t.noKey)
	} else {
		var words strings.Builder
		for _, u := range read.utterances {
			fmt.Fprintf(&words, "%s: %s\n", u.Speaker, u.Text)
		}
		inferred := t.proposer.Propose(ctx, words.String())
		proposal.Participants, proposal.Date, proposal.Origin, proposal.Title, proposal.Declined = inferred.Participants, inferred.Date, inferred.Origin, inferred.Title, inferred.Declined
	}
	if read.huddle != nil {
		proposal.Date = read.huddle.Start.Format(time.DateOnly)
	}
	return proposal
}

// keyOf is the first pairKey or occurrenceKey a capture among parts carries:
// read from custody, never inferred. "" where none does, or custody could not
// be read, and the operator types one.
func (t transcriptIntake) keyOf(ctx context.Context, parts []string) string {
	// No parts, no key: and no walk of custody, a GET per held capture hosted.
	if len(parts) == 0 {
		return ""
	}
	wanted := map[string]bool{}
	for _, id := range parts {
		wanted[id] = true
	}
	stored, err := storedMeetingCaptures(ctx, artifactstore.New(t.data, blocklistPepper()))
	if err != nil {
		return ""
	}
	for _, row := range stored {
		if !wanted[string(row.intake.ID)] {
			continue
		}
		if key := row.intake.Association.PairKey; key != "" {
			return key
		}
		if key := row.intake.Association.OccurrenceKey; key != "" {
			return key
		}
	}
	return ""
}

// file is attach under the confirmed key, or with none a meeting of its own
// on the confirmed date, then the provenance record beside the capture,
// create-only: a transcript filed before keeps the record it was filed with.
// It answers the capture and what it did; an error is a transcript not filed, while a proposal that could not be
// recorded is said and is not one. by names who asserted a date, and series
// the call's series key a live filer named, where the confirmed key is empty.
func (t transcriptIntake) file(ctx context.Context, vault, path string, body []byte, proposed, confirmed meetingapp.TranscriptProposal, series, by string) (artifactstore.Result, string, error) {
	ctx, listed := collectArrivals(ctx)
	defer listed()
	var filed artifactstore.Result
	var labels []string
	var err error
	said := "filed " + filepath.Base(path) + " against "
	if confirmed.Key != "" {
		filed, labels, err = attachTranscript(ctx, t.data, vault, path, body, confirmed.Key)
	} else {
		filed, labels, err = fileUnheldTranscript(ctx, t.data, vault, path, body, confirmed.Date, series, by)
		said = "filed " + filepath.Base(path) + " as "
	}
	if err != nil {
		return filed, "", err
	}
	said += strings.Join(labels, ", ")
	meetingKey := confirmed.Key
	if meetingKey == "" {
		meetingKey = filed.Intake.Association.OccurrenceKey
	}
	record, err := json.MarshalIndent(transcriptProvenance{
		Inferred:   true,
		MeetingKey: meetingKey,
		Detected:   proposed.Detected,
		Proposed:   proposedFields(proposed),
		Declined:   proposed.Declined,
		Model:      t.modelOf(proposed),
		Confirmed:  proposedFields(confirmed),
		RecordedAt: time.Now().UTC(),
	}, "", "  ")
	if err != nil {
		return filed, said + ", but its proposal was not recorded: " + err.Error(), nil
	}
	err = t.data.Create(ctx, artifactstore.ProposalKey(filed.Key), bytes.NewReader(append(record, '\n')))
	switch {
	case errors.Is(err, objectstore.ErrExists):
		return filed, said + "; it was filed before, and the proposal recorded then stands", nil
	case err != nil:
		return filed, said + ", but its proposal was not recorded: " + err.Error(), nil
	}
	return filed, said, nil
}

// transcriptProvenance is what serve's page's form recorded beside a
// capture: what a model proposed and what the operator confirmed of it. It is
// inferred provenance and never custody's own words, which stay in the
// sidecar exactly as attach wrote them; nothing assembles a meeting from it,
// and only its confirmed participants and origin are read back, by filings.
type transcriptProvenance struct {
	Inferred   bool            `json:"inferred"`
	MeetingKey string          `json:"meetingKey"`
	Detected   string          `json:"detected,omitempty"`
	Proposed   transcriptField `json:"proposed"`
	Declined   string          `json:"declined,omitempty"`
	Model      string          `json:"model,omitempty"`
	Confirmed  transcriptField `json:"confirmed"`
	RecordedAt time.Time       `json:"recordedAt"`
}

type transcriptField struct {
	Participants []string `json:"participants"`
	Date         string   `json:"date"`
	Origin       string   `json:"origin"`
	Title        string   `json:"title,omitempty"`
}

// modelOf is the model that proposed, which is this intake's proposer's, and
// none where it declined or there was no key to ask one with.
func (t transcriptIntake) modelOf(proposed meetingapp.TranscriptProposal) string {
	if t.proposer == nil || proposed.Declined != "" {
		return ""
	}
	return t.proposer.Model()
}

func proposedFields(p meetingapp.TranscriptProposal) transcriptField {
	return transcriptField{Participants: p.Participants, Date: p.Date, Origin: p.Origin, Title: p.Title}
}

// filings is what each transcript filed through serve's page was filed
// with, by the content hash of the capture its proposal sits beside: the
// people its filer named, so a meeting no source gave an attendee list can
// still say who its filer said was there, and the source label its confirmed
// origin draws. The proposal file records them and nothing else reads them
// back. An unreadable proposal is left out with a warning, as readEach leaves
// any unreadable record, and never fails the projection.
func filings(ctx context.Context, data objectstore.Reader) (map[string]meetingapp.Filing, error) {
	captures := artifactstore.NewReader(data)
	keys, err := captures.Proposed(ctx, intakedomain.SourceKindLocalFile)
	if err != nil {
		return nil, err
	}
	type filed struct {
		hash   string
		filing meetingapp.Filing
	}
	read, err := readEach(ctx, "transcript proposal", len(keys), func(i int) (filed, error) {
		object, err := data.Get(ctx, artifactstore.ProposalKey(keys[i]))
		if err != nil {
			return filed{}, err
		}
		var record transcriptProvenance
		if err := json.Unmarshal(object.Data, &record); err != nil {
			return filed{}, fmt.Errorf("%s: %w", artifactstore.ProposalKey(keys[i]), err)
		}
		capture, err := captures.Capture(ctx, keys[i])
		if err != nil {
			return filed{}, err
		}
		return filed{capture.Artifact.ContentHash, meetingapp.Filing{
			Named:  meetingapp.NamedByFiler(record.Proposed.Participants, record.Confirmed.Participants, record.Model),
			Origin: meetingapp.FiledOrigin(record.Confirmed.Origin),
			Title:  cmp.Or(record.Confirmed.Title, record.Proposed.Title),
		}}, nil
	})
	if err != nil {
		return nil, err
	}
	byHash := map[string]meetingapp.Filing{}
	for _, r := range read {
		if len(r.filing.Named.People) > 0 || r.filing.Origin != "" || r.filing.Title != "" {
			byHash[r.hash] = r.filing
		}
	}
	return byHash, nil
}
