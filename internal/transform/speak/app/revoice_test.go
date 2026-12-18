package app_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/morris-frank/cappy/internal/transform/speak/app"
)

type fakeDialoguer struct {
	mu    sync.Mutex
	fail  map[string]error // by model
	calls map[string][][]app.VoicedTurn
}

func (f *fakeDialoguer) SpeakDialogue(_ context.Context, model string, turns []app.VoicedTurn) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls == nil {
		f.calls = map[string][][]app.VoicedTurn{}
	}
	f.calls[model] = append(f.calls[model], turns)
	if err := f.fail[model]; err != nil {
		return nil, err
	}
	return []byte{1, 0}, nil
}

var pool = app.VoicePool{Female: []string{"f1", "f2", "f3"}, Male: []string{"m1", "m2", "m3"}}

func podcast(n int) []app.Turn {
	turns := make([]app.Turn, n)
	for i := range turns {
		turns[i] = app.Turn{Speaker: string(rune('A' + i%2)), Text: "Line number " + strings.Repeat("x", i%5) + "."}
	}
	return turns
}

// A speaker keeps one voice in every chunk, and two hosts get one voice of
// each register.
func TestRevoice_ASpeakerKeepsItsVoiceAcrossEveryChunk(t *testing.T) {
	d := &fakeDialoguer{}
	got, err := app.NewRevoicer(d, []string{"fish"}, pool).Revoice(context.Background(), podcast(40))
	if err != nil {
		t.Fatal(err)
	}
	if len(d.calls["fish"]) < 7 {
		t.Fatalf("asked %d chunks, want 40 turns in chunks of at most %d", len(d.calls["fish"]), app.RevoiceChunkTurns)
	}
	voiceOf := map[string]string{got.Cast[0].Text: got.Cast[0].Voice, got.Cast[1].Text: got.Cast[1].Voice}
	if got.Cast[0].Voice[0] == got.Cast[1].Voice[0] {
		t.Errorf("cast %v, want one female and one male voice", got.Cast)
	}
	i := 0
	for _, chunk := range d.calls["fish"] {
		if len(chunk) > app.RevoiceChunkTurns {
			t.Errorf("a chunk of %d turns", len(chunk))
		}
		for _, turn := range chunk {
			if want := voiceOf[string(rune('A'+i%2))]; turn.Voice != want {
				t.Fatalf("turn %d voiced %s, want %s", i, turn.Voice, want)
			}
			i++
		}
	}
}

func TestRevoice_DrawsADifferentCastPerCall(t *testing.T) {
	seen := map[string]bool{}
	for draw := range 3 {
		got, err := app.NewRevoicer(&fakeDialoguer{}, []string{"fish"}, pool, app.WithRevoiceDraw(func(n int) int { return draw % n })).
			Revoice(context.Background(), podcast(4))
		if err != nil {
			t.Fatal(err)
		}
		seen[got.Cast[0].Voice+got.Cast[1].Voice] = true
	}
	if len(seen) < 2 {
		t.Errorf("three draws gave casts %v, want them to differ", seen)
	}
}

// A model that fails a chunk is dropped for the next, whole: no conversation
// mixes two models.
func TestRevoice_FallsBackToTheNextModelForTheWholeConversation(t *testing.T) {
	d := &fakeDialoguer{fail: map[string]error{"s3": errors.New("503")}}
	got, err := app.NewRevoicer(d, []string{"s3", "s2"}, pool).Revoice(context.Background(), podcast(20))
	if err != nil {
		t.Fatal(err)
	}
	if got.Model != "s2" {
		t.Errorf("model %q, want the fallback s2", got.Model)
	}
	n := 0
	for _, c := range d.calls["s2"] {
		n += len(c)
	}
	if n != 20 {
		t.Errorf("the fallback spoke %d turns, want all 20", n)
	}
}

func TestRevoice_ARefusalOfTheWordsIsNotRetried(t *testing.T) {
	d := &fakeDialoguer{fail: map[string]error{"s3": app.ErrRejected}}
	_, err := app.NewRevoicer(d, []string{"s3", "s2"}, pool).Revoice(context.Background(), podcast(2))
	if !errors.Is(err, app.ErrRejected) || len(d.calls["s2"]) != 0 {
		t.Errorf("err %v, fallback calls %d; want the refusal and no fallback", err, len(d.calls["s2"]))
	}
}

func TestRevoice_ALongTurnIsCutToTheChunkLimit(t *testing.T) {
	long := strings.Repeat("A sentence of some length here. ", 200)
	d := &fakeDialoguer{}
	if _, err := app.NewRevoicer(d, []string{"fish"}, pool).Revoice(context.Background(), []app.Turn{{Speaker: "A", Text: long}}); err != nil {
		t.Fatal(err)
	}
	for _, c := range d.calls["fish"] {
		size := 0
		for _, turn := range c {
			size += len(turn.Text)
		}
		if size > app.RevoiceChunkChars {
			t.Errorf("a chunk of %d characters, over %d", size, app.RevoiceChunkChars)
		}
	}
}

// A pinned speaker keeps its voice on every call; the rest are still drawn,
// never from a pinned voice.
func TestRevoice_APinnedSpeakerKeepsItsVoice(t *testing.T) {
	for draw := range 3 {
		got, err := app.NewRevoicer(&fakeDialoguer{}, []string{"fish"}, pool,
			app.WithRevoiceDraw(func(n int) int { return draw % n }),
			app.WithRevoiceCast(map[string]string{"A": "m1"})).
			Revoice(context.Background(), podcast(4))
		if err != nil {
			t.Fatal(err)
		}
		if got.Cast[0].Voice != "m1" || got.Cast[1].Voice == "m1" {
			t.Errorf("draw %d gave cast %v, want A=m1 and B another voice", draw, got.Cast)
		}
	}
}
