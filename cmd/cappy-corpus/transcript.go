package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/gen/contract/transcriptline"
	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	intakeidgen "github.com/morris-frank/cappy/internal/intake/adapter/idgen"
	"github.com/morris-frank/cappy/internal/intake/adapter/jamie"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
	runlogdomain "github.com/morris-frank/cappy/internal/runlog/domain"
	"github.com/morris-frank/cappy/internal/transform/plaintext"
	"github.com/morris-frank/cappy/internal/transform/vtt"
)

// transcriptMediaType is what `cappy-worker recording transcribe` writes: one
// TranscriptLine per line, the canonical per-utterance record.
//
// readTranscript reads six formats, and says which it read: a Slack huddle
// transcript and a Jamie meeting (jamie.MediaType, its transcript markdown
// inside Jamie's JSON) by their bytes, and
// the other four by the operator's file name, never by a guess at the words: `.vtt` WebVTT,
// `.md` or `.markdown` markdown, `.txt` plain text, anything else JSONL. A
// `.txt` holding cues is plain text: deciding otherwise would be that guess.
const transcriptMediaType = "application/jsonl"

// The media types internal/transform/plaintext reads, untimed, and WebVTT's.
const (
	markdownMediaType  = "text/markdown"
	plainTextMediaType = "text/plain"
	vttMediaType       = "text/vtt"
)

// transcriptLineType is the only line kind this reads. The schema's `type` is
// deliberately open for sibling line kinds, so an unknown one is skipped rather
// than refused. TestBinaryLinks denies internal/transform/transcribe to this
// binary, because that context buys a transcription; the generated
// interchange type is not denied and is what crosses.
const transcriptLineType = "utterance"

// attachTranscript is serve's page's transcript form under a meeting key:
// custody, the run, the re-assembled meeting and the index. path is the
// capture's locator and body its bytes, read by the caller from an upload. It answers with the capture it filed and the label of each
// meeting it assembled.
func attachTranscript(ctx context.Context, data objectstore.Store, vault, path string, body []byte, meetingKey string) (artifactstore.Result, []string, error) {
	recorder, err := newRecorder()
	if err != nil {
		return artifactstore.Result{}, nil, err
	}
	store := artifactstore.New(data, blocklistPepper())

	// The meeting is read before the bytes are, so a key naming nothing costs
	// nobody a capture they then have to find and remove: custody is the one
	// thing here that cannot be undone.
	held, err := meetingCaptures(ctx, store, meetingKey)
	if err != nil {
		return artifactstore.Result{}, nil, err
	}
	if len(held.captureRows) == 0 {
		return artifactstore.Result{}, nil, fmt.Errorf("no capture in custody carries the key %q, so there is no meeting to file %s against", meetingKey, path)
	}

	read, err := readTranscript(path, body, time.Now().UTC())
	if err != nil {
		return artifactstore.Result{}, nil, err
	}

	runID, err := recorder.NewRunID()
	if err != nil {
		return artifactstore.Result{}, nil, err
	}
	startedAt := time.Now().UTC()
	invocation := fmt.Sprintf("cappy-corpus serve: file transcript %s --meeting %s", path, meetingKey)

	filed, err := takeTranscript(ctx, store, runID, path, read.mediaType, body, held)
	if err != nil {
		recordTranscriptRun(ctx, recorder, runID, invocation, startedAt, nil, err)
		return artifactstore.Result{}, nil, err
	}
	noteStored(ctx, filed)

	summary, err := assemble(ctx, data, vault, withFiled(held.captureRows, filed.Intake, read.utterances))
	if err != nil {
		recordTranscriptRun(ctx, recorder, runID, invocation, startedAt, &filed, err)
		return filed, nil, err
	}

	recordTranscriptRun(ctx, recorder, runID, invocation, startedAt, &filed, nil)

	var labels []string
	for _, row := range summary.Assembled {
		labels = append(labels, row.Meeting.Label())
	}
	return filed, labels, nil
}

// fileUnheldTranscript is attachTranscript for a transcript whose meeting
// custody does not hold yet, serve's page with no key: one run. A huddle is
// dated by its own header, and a date other than the
// header's refused; anything else becomes a meeting of its own on date, which
// the operator asserts, through fileDated. by names
// who asserted it, in the override's reason, and series is the Teams call's
// series key a live filer named, or "".
func fileUnheldTranscript(ctx context.Context, data objectstore.Store, vault, path string, body []byte, date, series, by string) (artifactstore.Result, []string, error) {
	recorder, err := newRecorder()
	if err != nil {
		return artifactstore.Result{}, nil, err
	}
	startedAt := time.Now().UTC()
	read, err := readTranscript(path, body, startedAt)
	if err != nil {
		return artifactstore.Result{}, nil, err
	}
	invocation := fmt.Sprintf("cappy-corpus serve: file transcript %s --meeting-date %s", path, date)
	if read.huddle != nil {
		if day := read.huddle.Start.Format(time.DateOnly); date != "" && date != day {
			return artifactstore.Result{}, nil, cli.NewExitError(exitInvalidInvocation, fmt.Errorf("%s is a Slack huddle transcript, dated %s by its own header, not %s", path, day, date))
		}
		invocation = fmt.Sprintf("cappy-corpus serve: file transcript %s", path)
	} else if _, err := time.Parse(time.DateOnly, date); err != nil {
		return artifactstore.Result{}, nil, cli.NewExitError(exitInvalidInvocation, fmt.Errorf("with no meeting key, a transcript is a meeting of its own on the day you assert, as YYYY-MM-DD, given %q", date))
	}

	runID, err := recorder.NewRunID()
	if err != nil {
		return artifactstore.Result{}, nil, err
	}
	intakeID, err := intakeidgen.New().NewIntakeID()
	if err != nil {
		return artifactstore.Result{}, nil, err
	}
	req := artifactstore.Request{
		IntakeID:     intakeID,
		RunID:        intakedomain.RunRef(runID),
		Source:       intakedomain.Source{Kind: intakedomain.SourceKindLocalFile, Locator: path},
		ArtifactKind: string(meetingdomain.KindTranscript),
		MediaType:    read.mediaType,
		CapturedAt:   startedAt,
		Body:         bytes.NewReader(body),
	}
	var filed artifactstore.Result
	var labels []string
	if read.huddle != nil {
		filed, labels, err = fileHuddleCapture(ctx, data, vault, req, *read.huddle)
	} else {
		hash, herr := contenthash.Reader(bytes.NewReader(body))
		if herr != nil {
			return artifactstore.Result{}, nil, herr
		}
		filed, labels, err = fileDated(ctx, data, vault, req, hash, read.utterances, standaloneMeeting{date: date, series: series}, by)
	}
	var custody *artifactstore.Result
	if filed.Intake.ID != "" {
		custody = &filed
	}
	recordTranscriptRun(ctx, recorder, runID, invocation, startedAt, custody, err)
	return filed, labels, err
}

// takeTranscript puts the bytes into custody, under the keys and the date the
// meeting's own captures carry.
//
// The keys are the operator's assertion, restated onto the artifact they
// addressed with it; the date is a restatement of what a source already said
// about this meeting and is carried with the source's own DateSource rather
// than re-labelled: a dateless capture merges with nothing, and a date cappy
// invented would be a grouping rule wearing an operator's name. Neither is an
// inference — nothing here reads a title, a
// time window or an attendee list — and the sidecar is what makes that
// readable afterwards, which is the whole reason it is written down rather
// than held for the length of one assembly.
func takeTranscript(
	ctx context.Context,
	store artifactstore.Store,
	runID runlogdomain.RunID,
	path, mediaType string,
	body []byte,
	held meetingHeld,
) (artifactstore.Result, error) {
	intakeID, err := intakeidgen.New().NewIntakeID()
	if err != nil {
		return artifactstore.Result{}, err
	}

	// OnChanged is left at its default: a locator whose stored bytes differ is
	// ErrChanged and the operator decides, which is exactly the
	// create-refuses-an-existing-object path this verb is meant to go through.
	return store.Put(ctx, artifactstore.Request{
		IntakeID:     intakeID,
		RunID:        intakedomain.RunRef(runID),
		Source:       intakedomain.Source{Kind: intakedomain.SourceKindLocalFile, Locator: path},
		ArtifactKind: string(meetingdomain.KindTranscript),
		MediaType:    mediaType,
		CapturedAt:   time.Now().UTC(),
		Association:  held.dated,
		Body:         bytes.NewReader(body),
	})
}

// meetingHeld is the meeting this verb was addressed to: every capture in
// custody the key reached, in the order the store listed them.
type meetingHeld struct {
	captureRows []meetingdomain.Capture
	dated       intakedomain.Association
}

// meetingCaptures reads back every capture that belongs to the meeting the key
// names.
//
// The closure and not one key's matches, because the two keys chain exactly as
// they do in meeting/domain's grouping: a recording sharing an occurrenceKey
// with a transcript that shares a pairKey with a second recording is one
// meeting with all three. A document assembled from less than the whole group
// would hold fewer parts than the one already stored, so it would supersede
// nothing and the index would show the meeting twice.
func meetingCaptures(ctx context.Context, store artifactstore.Store, key string) (meetingHeld, error) {
	stored, err := storedMeetingCaptures(ctx, store)
	if err != nil {
		return meetingHeld{}, err
	}

	wanted := map[string]bool{key: true}
	taken := make([]bool, len(stored))
	for grew := true; grew; {
		grew = false
		for i, row := range stored {
			if taken[i] || (!wanted[row.intake.Association.PairKey] && !wanted[row.intake.Association.OccurrenceKey]) {
				continue
			}
			taken[i], grew = true, true
			for _, k := range []string{row.intake.Association.PairKey, row.intake.Association.OccurrenceKey} {
				if k != "" {
					wanted[k] = true
				}
			}
		}
	}

	var held meetingHeld
	for i, row := range stored {
		if !taken[i] {
			continue
		}
		capture, err := toStoredCapture(ctx, store, row)
		if err != nil {
			return meetingHeld{}, err
		}
		held.captureRows = append(held.captureRows, capture)
		if held.dated.OccurredAt.IsZero() && !row.intake.Association.OccurredAt.IsZero() {
			held.dated = intakedomain.Association{
				PairKey:             row.intake.Association.PairKey,
				OccurrenceKey:       row.intake.Association.OccurrenceKey,
				OccurredAt:          row.intake.Association.OccurredAt,
				OccurredAtSource:    row.intake.Association.OccurredAtSource,
				OccurredAtPrecision: row.intake.Association.OccurredAtPrecision,
			}
		}
	}
	if len(held.captureRows) > 0 && held.dated.OccurredAt.IsZero() {
		return meetingHeld{}, fmt.Errorf("the captures under %q resolve no date, so the meeting is quarantined and a transcript filed against it would merge with nothing", key)
	}
	return held, nil
}

// storedCapture is one sidecar the store holds, with the key its bytes are at.
type storedCapture struct {
	key    string
	intake intakedomain.Intake
}

// storedMeetingCaptures reads every capture that could be part of a meeting.
//
// Every kind except the conversation ones, derived rather than listed: a
// message is never assembled into a meeting (intake/domain's ConversationKinds
// is the only statement of what a kind means) and a seventh kind is a meeting
// capture until that list says otherwise, which is the safe direction for a
// reader that is only ever going to match on a key it was given.
func storedMeetingCaptures(ctx context.Context, store artifactstore.Store) ([]storedCapture, error) {
	skipped := map[intakedomain.SourceKind]bool{}
	for _, kind := range intakedomain.ConversationKinds() {
		skipped[kind] = true
	}
	// A document kind is never a meeting's, save a local file
	// (DocumentKinds' doc): hosted, the rest are thousands of sidecars,
	// a GET each.
	for _, kind := range intakedomain.DocumentKinds() {
		if kind != intakedomain.SourceKindLocalFile {
			skipped[kind] = true
		}
	}

	var stored []storedCapture
	for _, kind := range intakedomain.SourceKinds() {
		if skipped[kind] {
			continue
		}
		keys, err := store.List(ctx, kind)
		if err != nil {
			return nil, err
		}
		read, err := readCaptures(ctx, store, keys)
		if err != nil {
			return nil, err
		}
		stored = append(stored, read...)
	}
	return stored, nil
}

// sidecarReaders bounds readCaptures: hosted, each sidecar is a GET, and a
// thousand of them in turn kept serve's transcript filing loading.
const sidecarReaders = 32

// readCaptures reads keys' sidecars concurrently, in keys' order.
func readCaptures(ctx context.Context, store artifactstore.Store, keys []string) ([]storedCapture, error) {
	read := make([]storedCapture, len(keys))
	errs := make([]error, len(keys))
	slots := make(chan struct{}, sidecarReaders)
	var wg sync.WaitGroup
	for i, key := range keys {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			intake, err := store.Capture(ctx, key)
			read[i], errs[i] = storedCapture{key: key, intake: intake}, err
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return read, nil
}

// toStoredCapture turns one sidecar into the capture assembly reads. A
// transcript is read back for its words; a recording is retained and not read,
// for the reason the refresh states at parseTranscript's caller.
func toStoredCapture(ctx context.Context, store artifactstore.Store, row storedCapture) (meetingdomain.Capture, error) {
	capture := fromIntake(row.intake)
	if capture.Kind != meetingdomain.KindTranscript {
		return capture, nil
	}

	data, err := store.Read(ctx, row.key)
	if err != nil {
		return meetingdomain.Capture{}, err
	}
	switch row.intake.Artifact.MediaType {
	case jamie.MediaType:
		meeting, err := jamie.Decode(data)
		if err == nil {
			capture.Utterances, err = jamieUtterances(meeting)
		}
		if err != nil {
			return meetingdomain.Capture{}, fmt.Errorf("read transcript %s: %w", row.intake.Artifact.Location, err)
		}
	case transcriptMediaType:
		utterances, err := decodeTranscriptLines(data)
		if err != nil {
			return meetingdomain.Capture{}, fmt.Errorf("read transcript %s: %w", row.intake.Artifact.Location, err)
		}
		capture.Utterances = utterances
	case markdownMediaType:
		capture.Utterances = plaintextUtterances(data)
	default:
		// A huddle transcript is told from a Teams one by its bytes: the sidecar keeps no origin, and text/plain names neither.
		if intakedomain.Detect(bytes.NewReader(data), int64(len(data))).Origin == intakedomain.OriginSlackHuddle {
			huddle, err := intakedomain.ParseSlackHuddle(data, row.intake.CapturedAt)
			if err != nil {
				return meetingdomain.Capture{}, fmt.Errorf("parse transcript %s: %w", row.intake.Artifact.Location, err)
			}
			capture.Utterances = huddleUtterances(huddle)
			return capture, nil
		}
		if row.intake.Artifact.MediaType == plainTextMediaType {
			capture.Utterances = plaintextUtterances(data)
			return capture, nil
		}
		utterances, err := vttUtterances(data)
		if err != nil {
			return meetingdomain.Capture{}, fmt.Errorf("parse transcript %s: %w", row.intake.Artifact.Location, err)
		}
		capture.Utterances = utterances
	}
	return capture, nil
}

// withFiled is the group assembly is handed: the meeting's captures, and this
// run's transcript among them exactly once.
//
// Once, because filing the same file twice is the store answering "unchanged"
// with the capture it already held — which the key has already found. Appending
// it anyway put one transcript in the document twice, as a canonical part and a
// second copy of itself, and the two documents then superseded neither.
//
// Its utterances are the ones parsed before the bytes were stored, so a file
// that is not a transcript is refused before custody rather than after.
func withFiled(held []meetingdomain.Capture, intake intakedomain.Intake, utterances []meetingdomain.Utterance) []meetingdomain.Capture {
	for _, capture := range held {
		if capture.IntakeID == string(intake.ID) {
			return held
		}
	}
	filed := fromIntake(intake)
	filed.Utterances = utterances
	return append(held, filed)
}

// fromIntake is the translation the composition root owns: what a source said,
// as what the meeting unit believes, over a sidecar read back or (toCapture)
// the intake a fetch just wrote.
func fromIntake(intake intakedomain.Intake) meetingdomain.Capture {
	association := intake.Association
	capture := meetingdomain.Capture{
		IntakeID:            string(intake.ID),
		SourceKind:          string(intake.Source.Kind),
		Kind:                meetingdomain.Kind(intake.Artifact.Kind),
		ContentHash:         intake.Artifact.ContentHash,
		MediaType:           intake.Artifact.MediaType,
		CapturedAt:          intake.CapturedAt,
		PairKey:             association.PairKey,
		OccurrenceKey:       association.OccurrenceKey,
		SeriesKey:           association.SeriesKey,
		OccurredAt:          association.OccurredAt,
		OccurredAtSource:    meetingdomain.DateSource(association.OccurredAtSource),
		OccurredAtPrecision: meetingdomain.DatePrecision(association.OccurredAtPrecision),
		Title:               association.Title,
		SourceURL:           association.SourceURL,
		Speakers:            association.Speakers,
		Summary:             association.Summary,
	}
	for _, participant := range association.Participants {
		capture.Participants = append(capture.Participants, meetingdomain.Participant{
			DisplayName: participant.DisplayName,
			Handle:      participant.Handle,
			Role:        participant.Role,
		})
	}
	if started, ok := granularStart(intake); ok {
		capture.Live = true
		if capture.OccurredAt.IsZero() {
			capture.OccurredAt = started
			capture.OccurredAtSource = meetingdomain.DateSourceFilenameParsed
			capture.OccurredAtPrecision = meetingdomain.DatePrecisionDateTime
		}
	}
	return capture
}

// granularName is the name Granular files a call's captions under through
// serve's page, granular-<epoch milliseconds the captions began>.vtt
// (granular's src/serve.js).
var granularName = regexp.MustCompile(`^granular-(\d{13})\.vtt$`)

// granularStart is when the captions of a call Granular filed began, read off
// the name it filed them under, which every Granular filing carries.
func granularStart(intake intakedomain.Intake) (time.Time, bool) {
	if intake.Source.Kind != intakedomain.SourceKindLocalFile || intake.Artifact.Kind != string(meetingdomain.KindTranscript) {
		return time.Time{}, false
	}
	match := granularName.FindStringSubmatch(filepath.Base(intake.Source.Locator))
	if match == nil {
		return time.Time{}, false
	}
	ms, err := strconv.ParseInt(match[1], 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	return time.UnixMilli(ms).UTC(), true
}

// transcriptRead is a transcript as readTranscript read it: its words, the
// media type it is filed under, which format it was read as, and the huddle
// where Slack wrote it, which dates itself.
type transcriptRead struct {
	utterances []meetingdomain.Utterance
	mediaType  string
	format     string
	huddle     *intakedomain.SlackHuddle
}

// readTranscript decodes the bytes path held, in any of the six formats the
// media type's comment names, so serve's page refuses and reads every
// format alike. The bytes go
// into custody exactly as they were handed over — the words are parsed from
// the same copy that is stored, so nothing can be filed as a transcript that
// cappy could not read. at resolves a huddle's year, as a capture's time does.
func readTranscript(path string, body []byte, at time.Time) (transcriptRead, error) {
	detection := intakedomain.Detect(bytes.NewReader(body), int64(len(body)))
	read := transcriptRead{mediaType: transcriptMediaType, format: "cappy-worker recording transcribe's JSONL"}
	var err error
	meeting, jamieErr := jamie.Decode(body)
	switch {
	case jamieErr == nil && meeting.Transcript != "":
		read.mediaType, read.format = jamie.MediaType, "a Jamie meeting"
		read.utterances, err = jamieUtterances(meeting)
	case detection.Origin == intakedomain.OriginSlackHuddle:
		huddle, perr := intakedomain.ParseSlackHuddle(body, at)
		if perr != nil {
			return transcriptRead{}, fmt.Errorf("read %s: %w", path, perr)
		}
		read = transcriptRead{utterances: huddleUtterances(huddle), mediaType: detection.MediaType, format: "a Slack huddle transcript, dated by its own header", huddle: &huddle}
	case detection.Kind == intakedomain.KindAudio || detection.Kind == intakedomain.KindVideo:
		return transcriptRead{}, fmt.Errorf("%s is %s: cappy-worker recording transcribe makes a transcript of it first", path, detection.MediaType)
	case detection.MediaType != "":
		return transcriptRead{}, fmt.Errorf("%s is %s, not a transcript", path, detection.MediaType)
	default:
		switch strings.ToLower(filepath.Ext(path)) {
		case ".vtt":
			read.mediaType, read.format = vttMediaType, "WebVTT"
			read.utterances, err = vttUtterances(body)
		case ".md", ".markdown":
			read.mediaType, read.format = markdownMediaType, "markdown"
			read.utterances = plaintextUtterances(body)
		case ".txt":
			read.mediaType, read.format = plainTextMediaType, "plain text"
			read.utterances = plaintextUtterances(body)
		default:
			read.utterances, err = decodeTranscriptLines(body)
		}
	}
	if err != nil {
		return transcriptRead{}, fmt.Errorf("read %s as %s: %w", path, read.format, err)
	}
	if len(read.utterances) == 0 {
		return transcriptRead{}, fmt.Errorf("%s names no utterances, so there is nothing to file", path)
	}
	return read, nil
}

// vttUtterances reads WebVTT's cues, every one timed by definition.
func vttUtterances(body []byte) ([]meetingdomain.Utterance, error) {
	parsed, err := vtt.Parse(string(body))
	if err != nil {
		return nil, err
	}
	var utterances []meetingdomain.Utterance
	for _, u := range parsed {
		utterances = append(utterances, meetingdomain.Utterance{Speaker: u.Speaker, Text: u.Text, Timed: true, Start: u.Start, End: u.End})
	}
	return utterances, nil
}

// plaintextUtterances reads a markdown or plain-text transcript, untimed.
func plaintextUtterances(body []byte) []meetingdomain.Utterance {
	var utterances []meetingdomain.Utterance
	for _, u := range plaintext.Parse(string(body)) {
		utterances = append(utterances, meetingdomain.Utterance{Speaker: u.Speaker, Text: u.Text})
	}
	return utterances
}

// decodeTranscriptLines reads the JSONL `cappy-worker recording transcribe` writes. A line
// that will not decode fails the read rather than being skipped: a transcript
// cappy stored half of is worse than one it refused.
func decodeTranscriptLines(body []byte) ([]meetingdomain.Utterance, error) {
	var utterances []meetingdomain.Utterance
	for i, raw := range strings.Split(string(body), "\n") {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		var line transcriptline.TranscriptLine
		if err := json.Unmarshal([]byte(raw), &line); err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		if line.Type != transcriptLineType {
			continue
		}
		var speaker string
		if len(line.Who) > 0 {
			speaker = line.Who[0]
		}
		utterances = append(utterances, meetingdomain.Utterance{
			Speaker: speaker,
			Text:    line.Text,
			// A TranscriptLine's startMs and endMs are required by the schema,
			// so every line that decoded is timed.
			Timed: true,
			Start: time.Duration(line.StartMs) * time.Millisecond,
			End:   time.Duration(line.EndMs) * time.Millisecond,
		})
	}
	return utterances, nil
}

// recordTranscriptRun writes this launch's one run. The transcript is an
// *input*: cappy read it and took custody of it, and calling it an output
// would claim cappy produced words it was handed — the same edge `file`
// declines to draw. The custody statement is the intake reference beside it.
func recordTranscriptRun(
	ctx context.Context,
	recorder *runlogapp.Recorder,
	runID runlogdomain.RunID,
	invocation string,
	startedAt time.Time,
	filed *artifactstore.Result,
	runErr error,
) {
	record := runlogapp.Record{
		ID:                runID,
		Tool:              "mario file-transcript",
		InvocationSummary: invocation,
		StartedAt:         startedAt,
		FinishedAt:        time.Now().UTC(),
	}
	if filed != nil {
		record.Inputs = []runlogapp.Artifact{{
			Ref: artifact.Ref{Kind: string(meetingdomain.KindTranscript), Location: filed.Path, ContentHash: filed.Intake.Artifact.ContentHash, MediaType: filed.Intake.Artifact.MediaType},
		}}
		intakeRef := runlogdomain.IntakeRef(filed.Intake.ID)
		record.Intake = &intakeRef
	}

	// A run that cannot be recorded does not undo the work it did, and a
	// failure here must not replace the failure the operator is being told
	// about.
	if runErr != nil {
		_, _ = recorder.RecordFailed(ctx, record, runlogdomain.RunError{Code: "file_transcript_failed", Message: runErr.Error()})
		return
	}
	_, _ = recorder.RecordCompleted(ctx, record)
}
