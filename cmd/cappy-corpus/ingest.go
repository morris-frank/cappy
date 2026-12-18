package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/meeting/adapter/overridestore"
	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/transform/vtt"
)

// fileHuddleCapture puts a huddle transcript into custody, dated and titled by
// the header Slack wrote, and assembles its meeting.
// Who the turns name as speaking goes to speakers, and to participants by the
// Slack handle the transcript wrote (SlackHuddle.Attendees): a huddle invites
// nobody, so who spoke is the only roster it has. Recorded in the sidecar, so
// every later assembly reads the same roster, and never as an address: a
// handle grants only as config.toml's roster says when the meeting is read.
//
// The date is source-provided although Slack writes no year: ParseSlackHuddle
// takes the latest such day not after the capture, stated there.
func fileHuddleCapture(ctx context.Context, data objectstore.Store, vault string, req artifactstore.Request, huddle intakedomain.SlackHuddle) (artifactstore.Result, []string, error) {
	req.ArtifactKind = intakedomain.KindTranscript
	req.Association = intakedomain.Association{
		OccurredAt:          huddle.Start,
		OccurredAtSource:    intakedomain.DateSourceProvided,
		OccurredAtPrecision: intakedomain.DatePrecisionDateTime,
		Title:               huddle.Title,
		Speakers:            huddle.Speakers,
		Participants:        huddle.Attendees(),
	}
	filed, err := artifactstore.New(data, blocklistPepper()).Put(ctx, req)
	if err != nil {
		return artifactstore.Result{}, nil, err
	}
	noteStored(ctx, filed)
	labels, err := assembleFiled(ctx, data, vault, filed.Intake, huddleUtterances(huddle))
	return filed, labels, err
}

// assembleFiled assembles the meeting one capture no other pairs with makes.
func assembleFiled(ctx context.Context, data objectstore.Store, vault string, filed intakedomain.Intake, utterances []meetingdomain.Utterance) ([]string, error) {
	summary, err := assemble(ctx, data, vault, withFiled(nil, filed, utterances))
	if err != nil {
		return nil, err
	}
	labels := make([]string, 0, len(summary.Assembled))
	for _, row := range summary.Assembled {
		labels = append(labels, row.Meeting.Label())
	}
	return labels, nil
}

// standaloneMeeting is what an operator asserts about a recording or transcript
// no held capture pairs with: the day it was, and optionally what it was called.
type standaloneMeeting struct {
	date, title string
	// series is the Teams call's series key a live filing names, which
	// joins it with the Teams capture of that call (meeting/domain's
	// seriesKey); "" from add, which knows none.
	series string
}

// fileDated is the one path a capture no other pairs with becomes a meeting on
// the operator's word, by serve's page: the bytes, whose hash is hash, go into custody under an occurrence key
// of their own, the bytes', so a later attach can name it, and the
// day is a date override with a reason naming by — the override's own kind,
// never the sidecar. The title is the capture's, as a file name is: the
// operator is the only source a local file has.
//
// Bytes custody already holds under any other key are a meeting's already, and
// a conflict: override dates or links those. The same bytes filed again change
// nothing — the capture and the override in force are found, not written, and
// answered as unchanged — and another day for them is a conflict a withdraw
// answers.
func fileDated(ctx context.Context, data objectstore.Store, vault string, req artifactstore.Request, hash string, utterances []meetingdomain.Utterance, meeting standaloneMeeting, by string) (artifactstore.Result, []string, error) {
	key := "add:" + hash
	store := artifactstore.New(data, blocklistPepper())
	stored, err := storedMeetingCaptures(ctx, store)
	if err != nil {
		return artifactstore.Result{}, nil, err
	}
	var filed *artifactstore.Result
	for _, row := range stored {
		if row.intake.Artifact.ContentHash != hash {
			continue
		}
		if row.intake.Association.OccurrenceKey != key {
			return artifactstore.Result{}, nil, cli.NewExitError(exitConflict, fmt.Errorf("%s is already a meeting's, held as %s %s: cappy-corpus corpus override dates or links it", req.Source.Locator, row.intake.Source.Kind, row.intake.Source.Locator))
		}
		filed = &artifactstore.Result{Intake: row.intake, Outcome: artifactstore.OutcomeUnchanged, Path: row.intake.Artifact.Location, Key: row.key}
	}
	if filed == nil {
		req.Association = intakedomain.Association{OccurrenceKey: key, Title: meeting.title, SeriesKey: meeting.series}
		result, err := store.Put(ctx, req)
		if err != nil {
			return artifactstore.Result{}, nil, err
		}
		noteStored(ctx, result)
		filed = &result
	}

	overrides := meetingapp.NewOverrides(overrideLedger{overridestore.New(data)})
	_, err = overrides.Assert(ctx, meetingapp.Assertion{
		Kind:    meetingdomain.OverrideDate,
		Anchors: []string{hash},
		Date:    meeting.date,
		Reason:  "asserted by " + by + " for " + req.Source.Locator,
		RunID:   string(req.RunID),
	}, time.Now().UTC())
	if errors.Is(err, meetingapp.ErrOverrideInForce) {
		err = sameDate(ctx, overrides, hash, meeting.date)
	}
	if err != nil {
		return *filed, nil, err
	}

	labels, err := assembleFiled(ctx, data, vault, filed.Intake, utterances)
	return *filed, labels, err
}

// sameDate answers nil where the date override in force on anchor names day,
// and a conflict naming the day it does name otherwise.
func sameDate(ctx context.Context, overrides meetingapp.Overrides, anchor, day string) error {
	entries, err := overrides.InForce(ctx)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		o := entry.Override
		if o.Kind == meetingdomain.OverrideDate && o.Anchors[0] == anchor && o.Date != day {
			return cli.NewExitError(exitConflict, fmt.Errorf("these bytes are already dated %s by override %s: withdraw it first", o.Date, o.Hash))
		}
	}
	return nil
}

// huddleUtterances turns a huddle's turns into the meeting's words. Slack
// writes when a turn starts and not when it ends, so a turn ends where the
// next begins and the last where the header says the huddle did.
func huddleUtterances(huddle intakedomain.SlackHuddle) []meetingdomain.Utterance {
	utterances := make([]meetingdomain.Utterance, 0, len(huddle.Turns))
	for i, turn := range huddle.Turns {
		end := max(turn.At, huddle.Length)
		if i+1 < len(huddle.Turns) {
			end = max(turn.At, huddle.Turns[i+1].At)
		}
		speaker := turn.Speaker
		if speaker == "" {
			speaker = vtt.UnknownSpeaker
		}
		utterances = append(utterances, meetingdomain.Utterance{Speaker: speaker, Text: turn.Text, Timed: true, Start: turn.At, End: end})
	}
	return utterances
}
