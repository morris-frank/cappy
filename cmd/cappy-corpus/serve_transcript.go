package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	"github.com/morris-frank/cappy/internal/intake/adapter/teams"
	"github.com/morris-frank/cappy/internal/meeting/adapter/docstore"
	"github.com/morris-frank/cappy/internal/meeting/adapter/overridestore"
	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/kernel/slackid"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// pageTranscripts is the page's Transcripts: transcriptIntake's proposal and
// filing, under the reader IAP verified. A reader reads
// and files only against a meeting MayRead grants them, decided afresh on
// each post, never from what the form carried.
type pageTranscripts struct {
	intake      transcriptIntake
	slack       slackid.Directory
	projections *projectionFlight
}

// projectionFlight lets overlapping posts share one meetings projection
// build: on 2026-11-24 thirteen built one each and ran serve out of memory.
// It keeps nothing once the build returns, and each caller applies MayRead
// to the shared rows itself. Containment until attended reads a store.
type projectionFlight struct {
	mu   sync.Mutex
	call *projectionCall
}

type projectionCall struct {
	done       chan struct{}
	projection meetingapp.Projection
	err        error
}

// do builds once for every caller that arrives while a build runs. The build
// outlives a caller that leaves, so the others still get its rows.
func (f *projectionFlight) do(ctx context.Context, build func(context.Context) (meetingapp.Projection, error)) (meetingapp.Projection, error) {
	f.mu.Lock()
	c := f.call
	if c == nil {
		c = &projectionCall{done: make(chan struct{})}
		f.call = c
		go func() {
			c.projection, c.err = build(context.WithoutCancel(ctx))
			f.mu.Lock()
			f.call = nil
			f.mu.Unlock()
			close(c.done)
		}()
	}
	f.mu.Unlock()
	select {
	case <-c.done:
		return c.projection, c.err
	case <-ctx.Done():
		return meetingapp.Projection{}, ctx.Err()
	}
}

// attended is the capture ids of every meeting the reader may read, by the
// meeting's document hash: the meeting projection's answer under
// $CAPPY_CORPUS_PROJECTION=sql, refused as unavailable rather than guessed
// where it cannot answer for certain; under shadow Projector's, with the
// projection's asked beside it and any difference logged; Projector's alone
// where no projection is configured.
func (p pageTranscripts) attended(ctx context.Context) (map[string][]string, error) {
	reader, known := corpusapp.ReaderFrom(ctx)
	if !known {
		return nil, nil
	}
	projected, err := projectionIn(ctx, false)
	if projectionMode() == "sql" {
		if projected == nil {
			slog.ErrorContext(ctx, "meeting projection: serving sql with no projection open", "err", err)
			return nil, errAttendanceUnavailable
		}
		attended, err := projected.Attended(ctx, reader, p.slack)
		if err != nil {
			slog.ErrorContext(ctx, "meeting projection: attendance refused", "err", err)
			return nil, errAttendanceUnavailable
		}
		return attended, nil
	}
	legacy, err := p.projectorAttended(ctx, reader)
	if projected == nil || err != nil {
		return legacy, err
	}
	shadow, shadowErr := projected.Attended(ctx, reader, p.slack)
	switch mismatches := meetingapp.CompareAttended(shadow, legacy); {
	case shadowErr != nil:
		slog.WarnContext(ctx, "meeting projection shadow: no answer", "err", shadowErr)
	case len(mismatches) > 0:
		slog.WarnContext(ctx, "meeting projection shadow: mismatch", "meetings", len(mismatches), "first", mismatches[0].Meeting, "reason", mismatches[0].Reason)
	default:
		slog.InfoContext(ctx, "meeting projection shadow: agrees", "meetings", len(legacy))
	}
	return legacy, nil
}

// errAttendanceUnavailable is the projection unable to say for certain who
// attended what: the page's 503, never a stale grant.
var errAttendanceUnavailable = corpusapp.Refuse(corpusapp.ErrUnavailable, "who attended this meeting cannot be read just now; nothing was filed, try again shortly")

// projectorAttended is attended read by Projector over every stored
// document: the answer before the meeting projection, shadow's reference
// and the path where none is configured, one build shared by the posts that
// overlap it (projectionFlight).
func (p pageTranscripts) projectorAttended(ctx context.Context, reader string) (map[string][]string, error) {
	projection, err := p.projections.do(ctx, meetingapp.NewProjector(documentReader{docstore.New(p.intake.data)}, overridestore.New(p.intake.data)).Project)
	if err != nil {
		return nil, err
	}
	return meetingapp.AttendedFrom(projection.Rows, reader, p.slack), nil
}

// Propose reads body against a meeting the reader attended, or with no
// meeting as one custody does not hold yet, proposing no key.
func (p pageTranscripts) Propose(ctx context.Context, meeting, name string, body []byte) (corpusapp.TranscriptProposal, error) {
	var parts []string
	if meeting != "" {
		attended, err := p.attended(ctx)
		if err != nil {
			return corpusapp.TranscriptProposal{}, err
		}
		var ok bool
		if parts, ok = attended[meeting]; !ok {
			return corpusapp.TranscriptProposal{}, corpusapp.Refuse(corpusapp.ErrNotAttended, "this is not a meeting you attended, so a transcript is not yours to file against it")
		}
	}
	proposal := p.intake.propose(ctx, name, body, parts)
	if proposal.Refused != "" {
		return corpusapp.TranscriptProposal{}, corpusapp.Refuse(corpusapp.ErrNotTranscript, proposal.Refused)
	}
	if err := p.hold(ctx, body, proposal); err != nil {
		return corpusapp.TranscriptProposal{}, err
	}
	return corpusapp.TranscriptProposal{
		Key: proposal.Key, Participants: proposal.Participants, Date: proposal.Date, Origin: proposal.Origin,
		Detected: proposal.Detected, Declined: proposal.Declined,
	}, nil
}

// proposalStagingPrefix holds what Propose proposed until File records it,
// outside intake/ so no reader of custody sees one. It is keyed by the reader
// and the bytes they posted, so the form carries no proposal a browser could
// edit; reading the same bytes again replaces the proposal it holds. Filing
// leaves it, so filing again is custody's 409 rather than a missing proposal.
// Rejected: the proposal in a hidden field, which a reader could forge as the
// model's inference, and one in serve's memory, which Cloud Run's instances
// do not share between the two posts.
const proposalStagingPrefix = "transcript-proposal/"

func (p pageTranscripts) heldKey(ctx context.Context, body []byte) string {
	reader, _ := corpusapp.ReaderFrom(ctx)
	return proposalStagingPrefix + strings.TrimPrefix(contenthash.String(reader+"\n"+string(body)), "sha256:")
}

func (p pageTranscripts) hold(ctx context.Context, body []byte, proposal meetingapp.TranscriptProposal) error {
	data, err := json.Marshal(proposal)
	if err != nil {
		return err
	}
	key := p.heldKey(ctx, body)
	err = p.intake.data.Create(ctx, key, bytes.NewReader(data))
	if !errors.Is(err, objectstore.ErrExists) {
		return err
	}
	held, err := p.intake.data.Get(ctx, key)
	if err != nil {
		return err
	}
	return p.intake.data.Replace(ctx, key, data, held.Generation)
}

// File refuses a key whose captures no attended meeting cites before it
// files anything, then files through transcriptIntake. The locator names the
// reader and the file they posted: a second post of the same bytes under it
// is held already, and of other bytes is a change custody refuses.
//
// With no key it files a meeting of its own on the reader's date, as fileDated does.
// Its access is still its attendee list, and a transcript carries none, so
// filing one grants its filer nothing. A Teams call's thread and organiser
// posted with it are stamped as the call's series key, which joins the Teams
// capture of the same call on that date; under a key they are not needed, the
// meeting being named already, and are not read.
func (p pageTranscripts) File(ctx context.Context, name string, body []byte, confirmed corpusapp.TranscriptProposal) (string, error) {
	reader, _ := corpusapp.ReaderFrom(ctx)
	if confirmed.Key != "" {
		if err := p.mayFileUnder(ctx, confirmed.Key); err != nil {
			return "", err
		}
	}

	staged, err := p.intake.data.Get(ctx, p.heldKey(ctx, body))
	if errors.Is(err, objectstore.ErrNotFound) {
		return "", corpusapp.Refuse(corpusapp.ErrNotTranscript, "no proposal is held for these words from you: read the transcript again")
	}
	if err != nil {
		return "", err
	}
	var proposed meetingapp.TranscriptProposal
	if err := json.Unmarshal(staged.Data, &proposed); err != nil {
		return "", err
	}

	// The vault is only a workstation's: hosted, noteStore writes no note
	// whatever it is handed.
	var series string
	if confirmed.Key == "" && confirmed.MeetingThread != "" && confirmed.OrganizerOID != "" {
		series = teams.SeriesKey(confirmed.OrganizerOID, confirmed.MeetingThread)
	}
	filed, said, err := p.intake.file(ctx, os.Getenv(envVaultDir), "web:"+reader+"/"+name, body, proposed, pageProposal(confirmed), series, "cappy-corpus serve's page")
	var exit *cli.ExitError
	switch {
	case errors.As(err, &exit) && exit.Code() == exitInvalidInvocation:
		return "", corpusapp.Refuse(corpusapp.ErrNotTranscript, err.Error())
	case errors.As(err, &exit) && exit.Code() == exitConflict && confirmed.Key == "":
		// In words of its own: fileDated's names where the bytes are held,
		// which may be a meeting this reader does not attend.
		return "", corpusapp.Refuse(corpusapp.ErrHeld, "custody already holds these words, as another meeting's or dated otherwise; nothing was filed")
	case errors.Is(err, artifactstore.ErrChanged) || errors.Is(err, objectstore.ErrExists) || errors.Is(err, objectstore.ErrStale):
		return "", corpusapp.Refuse(corpusapp.ErrHeld, "custody already holds other words as "+name+" from you; nothing was overwritten")
	case err != nil:
		return "", err
	case filed.Outcome != artifactstore.OutcomeCreated:
		return "", corpusapp.Refuse(corpusapp.ErrHeld, "custody already holds this transcript; nothing was overwritten")
	}
	return said, nil
}

// mayFileUnder refuses a key whose captures no meeting the reader attended
// cites.
func (p pageTranscripts) mayFileUnder(ctx context.Context, key string) error {
	attended, err := p.attended(ctx)
	if err != nil {
		return err
	}
	held, err := meetingCaptures(ctx, artifactstore.New(p.intake.data, blocklistPepper()), key)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(held.captureRows, func(c meetingdomain.Capture) bool {
		for _, parts := range attended {
			if slices.Contains(parts, c.IntakeID) {
				return true
			}
		}
		return false
	}) {
		return corpusapp.Refuse(corpusapp.ErrNotAttended, "the key "+key+" names no meeting you attended, so a transcript is not yours to file under it")
	}
	return nil
}

func pageProposal(p corpusapp.TranscriptProposal) meetingapp.TranscriptProposal {
	return meetingapp.TranscriptProposal{
		Key: p.Key, Participants: p.Participants, Date: p.Date, Origin: p.Origin,
		Detected: p.Detected, Declined: p.Declined,
	}
}
