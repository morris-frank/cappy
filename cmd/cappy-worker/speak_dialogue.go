package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/gen/contract/transcriptline"
	llmapp "github.com/morris-frank/cappy/internal/llm/app"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/secrets"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
	rundomain "github.com/morris-frank/cappy/internal/runlog/domain"
	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
	"github.com/morris-frank/cappy/internal/transform/plaintext"
	"github.com/morris-frank/cappy/internal/transform/speak/adapter/openrouter"
	speakapp "github.com/morris-frank/cappy/internal/transform/speak/app"
	"github.com/morris-frank/cappy/internal/transform/vtt"
)

// Dialogue is `speech-dialogue`: a transcript spoken a voice per speaker, a
// speaker in the library cloned from their own (speakersIndex), recorded as speak's run with no artifact, for apiSpeech's reason.
func (apiWorker) Dialogue(ctx context.Context, caller, transcript string) (surfaceapi.Audio, error) {
	turns, err := transcriptTurns(transcript)
	if err != nil {
		return surfaceapi.Audio{}, fmt.Errorf("%w: %w", surfaceapi.ErrRefused, err)
	}
	apiKey, err := secrets.Resolve(openrouterCredentialNames...)
	if err != nil {
		return surfaceapi.Audio{}, err
	}
	synth, err := newSynthesizer(apiKey)
	if err != nil {
		return surfaceapi.Audio{}, err
	}
	store, err := dataStore()
	if err != nil {
		return surfaceapi.Audio{}, err
	}
	references, err := speakerReferences(ctx, store)
	if err != nil {
		return surfaceapi.Audio{}, err
	}
	recorder, err := newRecorder()
	if err != nil {
		return surfaceapi.Audio{}, err
	}
	cast := speakapp.Cast{
		Cloner:     newCloner(apiKey),
		References: references,
		Registrar:  speakerRegisters{store: store, judge: llmapp.NewRegisterJudge(newDecider(apiKey))},
	}
	rec := runlogapp.Record{Tool: "mario speak", InvocationSummary: "api speech-dialogue", StartedAt: time.Now().UTC(), Member: caller}
	audio, speakErr := speakapp.NewSpeaker(synth).SpeakTurns(ctx, turns, cast)
	rec.FinishedAt = time.Now().UTC()
	if speakErr != nil {
		_, err := recorder.RecordFailed(ctx, rec, rundomain.RunError{Code: "speak_failed", Message: speakErr.Error()})
		return surfaceapi.Audio{}, errors.Join(speechRefusal(speakErr), err)
	}
	if _, err := recorder.RecordCompleted(ctx, rec); err != nil {
		return surfaceapi.Audio{}, err
	}
	return spokenAudio(audio, "dialogue.wav", nil)
}

// Revoice is `speech-revoice`: a conversation's transcript spoken in a stock
// cast drawn afresh, several turns a request (speakapp.Revoicer), recorded as
// Dialogue is. Script names the model and cast, so a revoicing can be told
// apart from another of the same transcript.
func (apiWorker) Revoice(ctx context.Context, caller, transcript string) (surfaceapi.Audio, error) {
	turns, err := transcriptTurns(transcript)
	if err != nil {
		return surfaceapi.Audio{}, fmt.Errorf("%w: %w", surfaceapi.ErrRefused, err)
	}
	apiKey, err := secrets.Resolve(openrouterCredentialNames...)
	if err != nil {
		return surfaceapi.Audio{}, err
	}
	client, err := openrouter.New(apiKey, openrouter.DefaultModel)
	if err != nil {
		return surfaceapi.Audio{}, err
	}
	recorder, err := newRecorder()
	if err != nil {
		return surfaceapi.Audio{}, err
	}
	rec := runlogapp.Record{Tool: "mario speak", InvocationSummary: "api speech-revoice", StartedAt: time.Now().UTC(), Member: caller}
	got, speakErr := speakapp.NewRevoicer(client, openrouter.RevoiceModels, openrouter.RevoicePool, speakapp.WithRevoiceCast(pinnedVoices(transcript))).Revoice(ctx, turns)
	rec.FinishedAt = time.Now().UTC()
	if speakErr != nil {
		_, err := recorder.RecordFailed(ctx, rec, rundomain.RunError{Code: "speak_failed", Message: speakErr.Error()})
		return surfaceapi.Audio{}, errors.Join(speechRefusal(speakErr), err)
	}
	cast := make([]string, len(got.Cast))
	for i, c := range got.Cast {
		cast[i] = c.Text + "=" + c.Voice
	}
	rec.InvocationSummary += " " + got.Model + " " + strings.Join(cast, " ")
	if _, err := recorder.RecordCompleted(ctx, rec); err != nil {
		return surfaceapi.Audio{}, err
	}
	audio, err := spokenAudio(got.WAV, "revoice.wav", nil)
	audio.Script = got.Model + " " + strings.Join(cast, " ")
	return audio, err
}

// newCloner builds the Cloner dialogue speaks a known person through, a
// variable for newSynthesizer's reason.
var newCloner = func(apiKey string) speakapp.Cloner {
	client, _ := openrouter.New(apiKey, openrouter.DefaultModel) // DefaultModel is always known
	return client
}

// The speaker library dialogue clones from, in the data store and placed there
// by hand: speakersIndex lists {speaker, slug} rows, each with its reference
// recording at speakers/<slug>/ref.wav. Absent, every speaker takes a stock
// voice. The operator decided on 2026-11-01 whose voices it holds.
const (
	speakersIndex     = "speakers/index.json"
	speakersRegisters = "speakers/registers.json"
)

// speakerReferences reads the library into each speaker's reference by name;
// a row without its recording is skipped.
func speakerReferences(ctx context.Context, store objectstore.Reader) (map[string][]byte, error) {
	obj, err := store.Get(ctx, speakersIndex)
	if errors.Is(err, objectstore.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the speaker library: %w", err)
	}
	var index struct {
		Speakers []struct{ Speaker, Slug string } `json:"speakers"`
	}
	if err := json.Unmarshal(obj.Data, &index); err != nil {
		return nil, fmt.Errorf("read %s: %w", speakersIndex, err)
	}
	references := map[string][]byte{}
	for _, row := range index.Speakers {
		ref, err := store.Get(ctx, path.Join("speakers", row.Slug, "ref.wav"))
		if errors.Is(err, objectstore.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read %s's reference: %w", row.Speaker, err)
		}
		references[row.Speaker] = ref.Data
	}
	return references, nil
}

// speakerRegisters is speakapp.Registrar over a cached judgement per name, so
// a speaker keeps their register however flaky the model: only a confident
// answer is kept, and a lost write is asked again next time.
type speakerRegisters struct {
	store objectstore.Store
	judge *llmapp.RegisterJudge
}

func (r speakerRegisters) Registers(ctx context.Context, names []string) map[string]speakapp.Register {
	known := map[string]string{}
	obj, err := r.store.Get(ctx, speakersRegisters)
	if err == nil {
		_ = json.Unmarshal(obj.Data, &known) // an unreadable cache is asked again
	}
	asked := false
	out := map[string]speakapp.Register{}
	for _, name := range names {
		key := strings.ToLower(strings.TrimSpace(name))
		register, ok := known[key]
		if !ok {
			if register = r.judge.Register(ctx, name); register != "" {
				known[key], asked = register, true
			}
		}
		switch register {
		case "female":
			out[name] = speakapp.RegisterFemale
		case "male":
			out[name] = speakapp.RegisterMale
		}
	}
	if asked {
		data, _ := json.Marshal(known)
		if errors.Is(err, objectstore.ErrNotFound) {
			_ = r.store.Create(ctx, speakersRegisters, bytes.NewReader(data))
		} else if err == nil {
			_ = r.store.Replace(ctx, speakersRegisters, data, obj.Generation)
		}
	}
	return out
}

// transcriptTurns reads a transcript by its content, since the API carries
// no filename: WebVTT by its signature, `recording transcribe`'s JSONL by a
// first line that is an object, anything else as `Speaker: text` lines. It
// is parsed to be spoken and filed nowhere: custody is cappy-corpus's.
func transcriptTurns(text string) ([]speakapp.Turn, error) {
	var turns []speakapp.Turn
	cues, err := vtt.Parse(text)
	switch {
	case err == nil:
		for _, c := range cues {
			turns = append(turns, speakapp.Turn{Speaker: c.Speaker, Text: c.Text})
		}
	case !errors.Is(err, vtt.ErrNotWebVTT):
		return nil, fmt.Errorf("read the transcript as WebVTT: %w", err)
	case strings.HasPrefix(strings.TrimSpace(text), "{"):
		if turns, err = jsonlTurns(text); err != nil {
			return nil, err
		}
	default:
		if loc := transcriptHeading.FindStringIndex(text); loc != nil {
			text = text[loc[1]:]
		} else if loc := plaintext.StampedLine.FindStringIndex(text); loc != nil {
			text = text[loc[0]:] // a note's summary precedes its first stamped line
		}
		for _, u := range plaintext.Parse(text) {
			// A note's summary comes before its first speaker and is nobody's words.
			if len(turns) == 0 && u.Speaker == plaintext.UnknownSpeaker {
				continue
			}
			turns = append(turns, speakapp.Turn{Speaker: u.Speaker, Text: u.Text})
		}
	}
	if len(turns) == 0 {
		return nil, errors.New("the transcript names no utterances")
	}
	return turns, nil
}

// pinnedVoices reads a transcript's front matter `voices:` block, each
// indented `speaker: voice id` line pinning that speaker; without it every
// speaker is drawn.
func pinnedVoices(text string) map[string]string {
	pinned := map[string]string{}
	head, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return pinned
	}
	head, _, _ = strings.Cut(head, "\n---")
	in := false
	for line := range strings.Lines(head) {
		line = strings.TrimRight(line, "\r\n")
		if line == "voices:" {
			in = true
			continue
		}
		if !in || !strings.HasPrefix(line, " ") {
			in = false
			continue
		}
		if who, voice, ok := strings.Cut(strings.TrimSpace(line), ":"); ok {
			pinned[strings.TrimSpace(who)] = strings.Trim(strings.TrimSpace(voice), `"'`)
		}
	}
	return pinned
}

// transcriptHeading is a meeting note's transcript section; what precedes it
// (summary, decisions) is not spoken.
var transcriptHeading = regexp.MustCompile(`(?im)^#{1,6}\s+transcript\s*$`)

// jsonlTurns reads `recording transcribe`'s JSONL: one utterance a line, its
// first speaker the turn's.
func jsonlTurns(text string) ([]speakapp.Turn, error) {
	var turns []speakapp.Turn
	for i, raw := range strings.Split(text, "\n") {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		var line transcriptline.TranscriptLine
		if err := json.Unmarshal([]byte(raw), &line); err != nil {
			return nil, fmt.Errorf("read the transcript's line %d: %w", i+1, err)
		}
		if line.Type != "utterance" {
			continue
		}
		turn := speakapp.Turn{Text: line.Text}
		if len(line.Who) > 0 {
			turn.Speaker = line.Who[0]
		}
		turns = append(turns, turn)
	}
	return turns, nil
}
