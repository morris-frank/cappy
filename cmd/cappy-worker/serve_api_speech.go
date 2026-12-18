package main

import (
	"context"
	"io"
	"strings"
	"time"

	llmapp "github.com/morris-frank/cappy/internal/llm/app"
	"github.com/morris-frank/cappy/internal/platform/secrets"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
	rundomain "github.com/morris-frank/cappy/internal/runlog/domain"
	speakapp "github.com/morris-frank/cappy/internal/transform/speak/app"
	transcribeapp "github.com/morris-frank/cappy/internal/transform/transcribe/app"
)

// apiSpeech binds the API's `speech-say` to speak's use case. The vendor key
// is resolved here and nowhere else — the surface never sees one — and per
// call rather than at startup on purpose: a daemon that refused to start over
// a missing speech key would take every other operation down with it, and
// the answer a caller needs is which credential is missing.
//
// It records its own run, because a run is what says an invocation happened.
// **It records no artifact**, and that is the deliberate part: an ArtifactRef
// names a location bytes can be fetched from, and audio answered to a desk is
// not one — cappy takes no custody of it. Recording a location nothing holds
// would put a citation in the archive that resolves nowhere. What would earn
// artifacts here is the audio being stored, which is a decision about custody
// rather than a field.
type apiSpeech struct{}

func (apiSpeech) Speak(ctx context.Context, member, text string) ([]byte, string, error) {
	apiKey, err := secrets.Resolve(openrouterCredentialNames...)
	if err != nil {
		return nil, "", err
	}
	recorder, err := newRecorder()
	if err != nil {
		return nil, "", err
	}

	startedAt := time.Now().UTC()
	synth, err := newSynthesizer(apiKey)
	if err != nil {
		return nil, "", err
	}
	audio, speakErr := speakapp.NewSpeaker(synth).Speak(ctx, strings.TrimSpace(text))
	rec := runlogapp.Record{
		// The archive's name for this capability, unchanged through two binary
		// renames and through every surface that asked: what asked is the
		// invocation's business, not the tool's.
		Tool:              "mario speak",
		InvocationSummary: "api speech-say",
		StartedAt:         startedAt,
		FinishedAt:        time.Now().UTC(),
		Member:            member,
	}
	if speakErr != nil {
		if _, err := recorder.RecordFailed(ctx, rec, rundomain.RunError{Code: "speak_failed", Message: speakErr.Error()}); err != nil {
			return nil, "", err
		}
		return nil, "", speakErr
	}
	if _, err := recorder.RecordCompleted(ctx, rec); err != nil {
		return nil, "", err
	}
	return audio, "speak.wav", nil
}

// apiExplanation binds the API's `speech-narrate` to the Explainer and the
// Speaker. Its one key, which pays for both, is resolved before either is
// spent, a declined rewrite speaks nothing, and the one `mario explain` run
// records no artifact, for apiSpeech's reason. The rewrite it spoke is
// answered beside the audio, for the desk to print.
type apiExplanation struct{}

func (apiExplanation) Explain(ctx context.Context, member, text string) ([]byte, string, string, error) {
	key, err := secrets.Resolve(openrouterCredentialNames...)
	if err != nil {
		return nil, "", "", err
	}
	synth, err := newSynthesizer(key)
	if err != nil {
		return nil, "", "", err
	}
	recorder, err := newRecorder()
	if err != nil {
		return nil, "", "", err
	}

	rec := runlogapp.Record{Tool: "mario explain", InvocationSummary: "api speech-narrate", StartedAt: time.Now().UTC(), Member: member}
	var audio []byte
	script, runErr := llmapp.NewExplainer(newCompleter(key)).Explain(ctx, text)
	if runErr == nil {
		audio, runErr = speakScript(ctx, speakapp.NewSpeaker(synth), script)
	}
	rec.FinishedAt = time.Now().UTC()
	if runErr != nil {
		if _, err := recorder.RecordFailed(ctx, rec, rundomain.RunError{Code: "explain_failed", Message: runErr.Error()}); err != nil {
			return nil, "", "", err
		}
		return nil, "", "", runErr
	}
	if _, err := recorder.RecordCompleted(ctx, rec); err != nil {
		return nil, "", "", err
	}
	return audio, "explanation.wav", script, nil
}

// transcribeRecorded is the API's one transcription, recorded as
// "mario transcribe" under summary, with no artifact for apiSpeech's reason.
func transcribeRecorded(ctx context.Context, member, summary string, audio io.Reader, filename string) (transcribeapp.Transcript, error) {
	backend, err := newTranscribeBackend()
	if err != nil {
		return transcribeapp.Transcript{}, err
	}
	recorder, err := newRecorder()
	if err != nil {
		return transcribeapp.Transcript{}, err
	}

	startedAt := time.Now().UTC()
	// No reporter: progress.Stages describes a terminal's line of dots, and
	// an API answer has no place to put one.
	transcript, transcribeErr := transcribeapp.NewTranscriber(backend).Transcribe(ctx, audio, filename, nil)
	rec := runlogapp.Record{
		Tool:              "mario transcribe",
		InvocationSummary: summary,
		StartedAt:         startedAt,
		FinishedAt:        time.Now().UTC(),
		Member:            member,
	}
	if transcribeErr != nil {
		if _, err := recorder.RecordFailed(ctx, rec, rundomain.RunError{Code: "transcription_failed", Message: transcribeErr.Error()}); err != nil {
			return transcribeapp.Transcript{}, err
		}
		return transcribeapp.Transcript{}, transcribeErr
	}
	if _, err := recorder.RecordCompleted(ctx, rec); err != nil {
		return transcribeapp.Transcript{}, err
	}
	return transcript, nil
}
