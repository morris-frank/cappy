package app_test

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/morris-frank/cappy/internal/transform/speak/app"
)

type fakeSynth struct {
	mu     sync.Mutex
	calls  []string
	voices []int
	pcm    []byte
	err    error
	// failOn is the 1-based call that returns err. Zero means every call does,
	// which is what a test about a failing provider wants; a specific number is
	// what a test about a failure partway through a long document wants.
	failOn int
}

func (f *fakeSynth) Synthesize(_ context.Context, text string, voice int) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, text)
	f.voices = append(f.voices, voice)
	if f.err != nil && (f.failOn == 0 || f.failOn == len(f.calls)) {
		return nil, f.err
	}
	return f.pcm, nil
}

func (f *fakeSynth) lastCall() string {
	if len(f.calls) == 0 {
		return ""
	}
	return f.calls[len(f.calls)-1]
}

func TestSpeaker_Speak_BuildsWAVFromPCM(t *testing.T) {
	pcm := []byte{1, 2, 3, 4, 5, 6}
	synth := &fakeSynth{pcm: pcm}
	speaker := app.NewSpeaker(synth)

	wav, err := speaker.Speak(context.Background(), "hello world")
	if err != nil {
		t.Fatalf("Speak() error = %v, want nil", err)
	}
	if synth.lastCall() != "hello world" {
		t.Errorf("Synthesize saw text %q, want %q", synth.lastCall(), "hello world")
	}
	if len(synth.calls) != 1 {
		t.Errorf("Synthesize called %d times, want 1 for text under the request limit", len(synth.calls))
	}

	if len(wav) != 44+len(pcm) {
		t.Fatalf("len(wav) = %d, want %d", len(wav), 44+len(pcm))
	}
	if string(wav[0:4]) != "RIFF" {
		t.Errorf("wav[0:4] = %q, want RIFF", wav[0:4])
	}
	if string(wav[8:12]) != "WAVE" {
		t.Errorf("wav[8:12] = %q, want WAVE", wav[8:12])
	}
	if string(wav[12:16]) != "fmt " {
		t.Errorf("wav[12:16] = %q, want %q", wav[12:16], "fmt ")
	}
	if got := binary.LittleEndian.Uint32(wav[16:20]); got != 16 {
		t.Errorf("fmt chunk size = %d, want 16", got)
	}
	if got := binary.LittleEndian.Uint16(wav[20:22]); got != 1 {
		t.Errorf("audio format = %d, want 1 (PCM)", got)
	}
	if got := binary.LittleEndian.Uint16(wav[22:24]); got != 1 {
		t.Errorf("channels = %d, want 1", got)
	}
	if got := binary.LittleEndian.Uint32(wav[24:28]); got != 24000 {
		t.Errorf("sample rate = %d, want 24000", got)
	}
	if got := binary.LittleEndian.Uint32(wav[28:32]); got != 48000 {
		t.Errorf("byte rate = %d, want 48000", got)
	}
	if got := binary.LittleEndian.Uint16(wav[32:34]); got != 2 {
		t.Errorf("block align = %d, want 2", got)
	}
	if got := binary.LittleEndian.Uint16(wav[34:36]); got != 16 {
		t.Errorf("bits per sample = %d, want 16", got)
	}
	if string(wav[36:40]) != "data" {
		t.Errorf("wav[36:40] = %q, want data", wav[36:40])
	}
	if got := binary.LittleEndian.Uint32(wav[40:44]); got != uint32(len(pcm)) {
		t.Errorf("data chunk size = %d, want %d", got, len(pcm))
	}
	if string(wav[44:]) != string(pcm) {
		t.Errorf("pcm payload = %v, want %v", wav[44:], pcm)
	}
	if got := binary.LittleEndian.Uint32(wav[4:8]); got != uint32(36+len(pcm)) {
		t.Errorf("RIFF chunk size = %d, want %d", got, 36+len(pcm))
	}
}

func TestSpeaker_Speak_EmptyTextRejected(t *testing.T) {
	speaker := app.NewSpeaker(&fakeSynth{})

	_, err := speaker.Speak(context.Background(), "")
	if err == nil {
		t.Fatal("Speak() error = nil, want an error for empty text")
	}
}

func TestSpeaker_Speak_OverTheWholeInputCeilingRejected(t *testing.T) {
	speaker := app.NewSpeaker(&fakeSynth{})
	text := strings.Repeat("a", app.MaxInputChars+1)

	_, err := speaker.Speak(context.Background(), text)
	if err == nil {
		t.Fatal("Speak() error = nil, want an error for text over the whole-input ceiling")
	}
}

func TestSpeaker_Speak_AtLimitAccepted(t *testing.T) {
	synth := &fakeSynth{pcm: []byte{1}}
	speaker := app.NewSpeaker(synth)
	text := strings.Repeat("a", app.MaxInputChars)

	if _, err := speaker.Speak(context.Background(), text); err != nil {
		t.Errorf("Speak() error = %v, want nil at exactly the limit", err)
	}
}

func TestSpeaker_Speak_SynthesizerErrorWrapped(t *testing.T) {
	wantErr := errors.New("provider unavailable")
	speaker := app.NewSpeaker(&fakeSynth{err: wantErr})

	_, err := speaker.Speak(context.Background(), "hello")
	if !errors.Is(err, wantErr) {
		t.Errorf("Speak() error = %v, want it to wrap %v", err, wantErr)
	}
}

// requestTexts drives one Speak call with a fake provider and returns the text
// of every request it made, which is what all the chunking tests assert on.
func requestTexts(t *testing.T, text string) []string {
	t.Helper()
	synth := &fakeSynth{pcm: []byte{1, 2}}
	if _, err := app.NewSpeaker(synth).Speak(context.Background(), text); err != nil {
		t.Fatalf("Speak() error = %v, want nil", err)
	}
	for i, call := range synth.calls {
		if n := utf8.RuneCountInString(call); n > app.MaxRequestChars {
			t.Fatalf("request %d is %d characters, over the %d limit", i+1, n, app.MaxRequestChars)
		}
	}
	return synth.calls
}

func TestSpeaker_Speak_LongTextBecomesSeveralRequests(t *testing.T) {
	paragraph := strings.TrimSpace(strings.Repeat("word ", 240)) // 1199 characters
	text := strings.Join([]string{paragraph, paragraph, paragraph, paragraph}, "\n\n")

	calls := requestTexts(t, text)

	if len(calls) < 2 {
		t.Fatalf("got %d requests for %d characters, want the text split", len(calls), utf8.RuneCountInString(text))
	}
	// Greedy packing, not one request per paragraph: two 1199-character
	// paragraphs and their separator fit inside one 3000-character request and
	// a third does not, so four paragraphs are two requests. Fewer generations
	// is the whole reason for packing rather than cutting every N characters.
	if len(calls) != 2 {
		t.Errorf("got %d requests, want 2 (paragraphs packed to fill each request)", len(calls))
	}
}

func TestSpeaker_Speak_SplitsOnParagraphsBeforeSentences(t *testing.T) {
	// Two paragraphs that cannot share a request. The cut belongs between them.
	first := strings.TrimSpace(strings.Repeat("alpha ", 300))
	second := strings.TrimSpace(strings.Repeat("beta ", 300))

	calls := requestTexts(t, first+"\n\n"+second)

	if len(calls) != 2 {
		t.Fatalf("got %d requests, want 2", len(calls))
	}
	if calls[0] != first || calls[1] != second {
		t.Error("the cut did not fall on the paragraph boundary")
	}
}

func TestSpeaker_Speak_SplitsOnSentencesWithinAParagraph(t *testing.T) {
	sentence := strings.TrimSpace(strings.Repeat("word ", 199)) + "." // 995 characters
	text := strings.TrimSpace(strings.Repeat(sentence+" ", 5))

	calls := requestTexts(t, text)

	if len(calls) < 2 {
		t.Fatalf("got %d requests, want the paragraph split", len(calls))
	}
	for i, call := range calls {
		if !strings.HasSuffix(call, ".") {
			t.Errorf("request %d does not end on a sentence: %q", i+1, tail(call))
		}
	}
}

func TestSpeaker_Speak_NeverCutsAWord(t *testing.T) {
	// One paragraph, one sentence, no punctuation to break on: the only
	// boundary left is between words, and no word may be split across requests.
	words := make([]string, 0, 900)
	for i := range 900 {
		words = append(words, "w"+strconv.Itoa(i))
	}
	text := strings.Join(words, " ")

	calls := requestTexts(t, text)

	if len(calls) < 2 {
		t.Fatalf("got %d requests, want the sentence split", len(calls))
	}
	var got []string
	for _, call := range calls {
		got = append(got, strings.Fields(call)...)
	}
	if len(got) != len(words) {
		t.Fatalf("requests carry %d words, want %d", len(got), len(words))
	}
	for i := range words {
		if got[i] != words[i] {
			t.Fatalf("word %d is %q, want %q — a word was cut or reordered", i, got[i], words[i])
		}
	}
}

func TestSpeaker_Speak_JoinsPartsWithSilence(t *testing.T) {
	// Every part's audio is the same non-zero byte, so anything zero in the
	// output is silence this package inserted at a join.
	pcm := []byte{7, 7, 7, 7}
	synth := &fakeSynth{pcm: pcm}
	first := strings.TrimSpace(strings.Repeat("alpha ", 300))
	second := strings.TrimSpace(strings.Repeat("beta ", 300))

	wav, err := app.NewSpeaker(synth).Speak(context.Background(), first+"\n\n"+second)
	if err != nil {
		t.Fatalf("Speak() error = %v, want nil", err)
	}
	if len(synth.calls) != 2 {
		t.Fatalf("got %d requests, want 2", len(synth.calls))
	}

	data := wav[44:]
	gap := len(data) - len(synth.calls)*len(pcm)
	if gap <= 0 {
		t.Fatalf("payload is %d bytes for %d parts of %d, want silence between them", len(data), len(synth.calls), len(pcm))
	}
	if gap%2 != 0 {
		t.Errorf("silence is %d bytes, which is not a whole 16-bit sample", gap)
	}
	for i, b := range data[len(pcm) : len(pcm)+gap] {
		if b != 0 {
			t.Fatalf("byte %d of the join is %d, want silence", i, b)
		}
	}
	// The header has to describe what was actually written, or a player reads
	// the wrong length and truncates the last part.
	if got := binary.LittleEndian.Uint32(wav[40:44]); got != uint32(len(data)) {
		t.Errorf("data chunk size = %d, want %d", got, len(data))
	}
	if got := binary.LittleEndian.Uint32(wav[4:8]); got != uint32(36+len(data)) {
		t.Errorf("RIFF chunk size = %d, want %d", got, 36+len(data))
	}
}

func TestSpeaker_Speak_FailurePartwayNamesThePart(t *testing.T) {
	wantErr := errors.New("provider unavailable")
	synth := &fakeSynth{pcm: []byte{1}, err: wantErr, failOn: 2}
	first := strings.TrimSpace(strings.Repeat("alpha ", 300))
	second := strings.TrimSpace(strings.Repeat("beta ", 300))

	_, err := app.NewSpeaker(synth).Speak(context.Background(), first+"\n\n"+second)
	if !errors.Is(err, wantErr) {
		t.Fatalf("Speak() error = %v, want it to wrap %v", err, wantErr)
	}
	if !strings.Contains(err.Error(), "part 2 of 2") {
		t.Errorf("Speak() error = %q, want it to name the part that failed", err)
	}
}

// tail is the last 40 characters of s, for an error message about a long
// request that should not print the whole request.
func tail(s string) string {
	runes := []rune(s)
	if len(runes) <= 40 {
		return s
	}
	return "..." + string(runes[len(runes)-40:])
}

func TestSpeaker_SpeakTurns_GivesEachSpeakerAVoiceAndMergesTheirRuns(t *testing.T) {
	synth := &fakeSynth{pcm: []byte{1, 2}}
	_, err := app.NewSpeaker(synth).SpeakTurns(context.Background(), []app.Turn{
		{Speaker: "Ana", Text: "Hello."},
		{Speaker: "Ben", Text: "Hi."},
		{Speaker: "Ben", Text: " "},
		{Speaker: "Ben", Text: "How are you?"},
		{Speaker: "Ana", Text: "Well."},
	}, app.Cast{})
	if err != nil {
		t.Fatalf("SpeakTurns() error = %v", err)
	}
	got := map[string]int{}
	for i, c := range synth.calls {
		got[c] = synth.voices[i]
	}
	if len(got) != 3 || got["Hello."] != got["Well."] || got["Hello."] == got["Hi.\n\nHow are you?"] {
		t.Errorf("voice by request = %v, want Ana's two runs in one voice and Ben's merged run in another", got)
	}
}

type registrar map[string]app.Register

func (r registrar) Registers(_ context.Context, names []string) map[string]app.Register {
	out := map[string]app.Register{}
	for _, n := range names {
		if reg, ok := r[n]; ok {
			out[n] = reg
		}
	}
	return out
}

func TestSpeaker_SpeakTurns_KeepsANamesVoiceInItsRegisterAcrossTranscripts(t *testing.T) {
	voiceOf := func(turns []app.Turn) map[string]int {
		synth := &fakeSynth{pcm: []byte{1, 2}}
		if _, err := app.NewSpeaker(synth).SpeakTurns(context.Background(), turns, app.Cast{
			Registrar: registrar{"Ana": app.RegisterFemale, "Ben": app.RegisterMale, "Cleo": app.RegisterFemale},
		}); err != nil {
			t.Fatalf("SpeakTurns() error = %v", err)
		}
		got := map[string]int{}
		for i, c := range synth.calls {
			got[c] = synth.voices[i]
		}
		return got
	}
	first := voiceOf([]app.Turn{{Speaker: "Ana", Text: "Ana"}, {Speaker: "Ben", Text: "Ben"}, {Speaker: "Cleo", Text: "Cleo"}})
	second := voiceOf([]app.Turn{{Speaker: "Cleo", Text: "Cleo"}, {Speaker: "Ana", Text: "Ana"}, {Speaker: "Ben", Text: "Ben"}})
	if fmt.Sprint(first) != fmt.Sprint(second) {
		t.Errorf("voices = %v then %v, want each name's voice whoever spoke first", first, second)
	}
	if first["Ana"]%2 != 0 || first["Cleo"]%2 != 0 || first["Ben"]%2 != 1 {
		t.Errorf("voices = %v, want the female names on even voices and the male one odd", first)
	}
	if first["Ana"] == first["Cleo"] {
		t.Errorf("voices = %v, want two female speakers apart while the register has room", first)
	}
}

type fakeCloner struct {
	mu   sync.Mutex
	refs []string
}

func (f *fakeCloner) Clone(_ context.Context, _ string, reference []byte) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refs = append(f.refs, string(reference))
	return []byte{1, 2}, nil
}

func TestSpeaker_SpeakTurns_ClonesAKnownSpeakerByATruncatedName(t *testing.T) {
	synth := &fakeSynth{pcm: []byte{1, 2}}
	cloner := &fakeCloner{}
	_, err := app.NewSpeaker(synth).SpeakTurns(context.Background(), []app.Turn{
		{Speaker: "Hugo St", Text: "Hello."},
		{Speaker: "Ana", Text: "Hi."},
		{Speaker: "Jo", Text: "Hey."},
	}, app.Cast{Cloner: cloner, References: map[string][]byte{
		"Hugo Stone":   []byte("hugo"),
		"Joanna Smith": []byte("joanna"),
	}})
	if err != nil {
		t.Fatalf("SpeakTurns() error = %v", err)
	}
	if fmt.Sprint(cloner.refs) != "[hugo]" {
		t.Errorf("cloned with %v, want only Hugo's reference: Jo is too short to match by prefix", cloner.refs)
	}
	if fmt.Sprint(synth.calls) != "[Hi. Hey.]" && fmt.Sprint(synth.calls) != "[Hey. Hi.]" {
		t.Errorf("stock voices spoke %v, want Ana's and Jo's turns", synth.calls)
	}
}

func TestSpeaker_SpeakTurns_SpeaksNoTagEmojiOrPunctuationAlone(t *testing.T) {
	synth := &fakeSynth{pcm: []byte{1, 2}}
	_, err := app.NewSpeaker(synth).SpeakTurns(context.Background(), []app.Turn{
		{Speaker: "Ana", Text: "Hello [laughs] there."},
		{Speaker: "Ben", Text: "[laughter]"},
		{Speaker: "Ben", Text: "👍"},
		{Speaker: "Ben", Text: "-"},
		{Speaker: "Ana", Text: "Agreed."},
	}, app.Cast{})
	if err != nil {
		t.Fatalf("SpeakTurns() error = %v", err)
	}
	if got, want := strings.Join(synth.calls, "|"), "Hello there.\n\nAgreed."; got != want {
		t.Errorf("calls = %q, want %q: Ben said nothing speakable, so Ana's turns are one", got, want)
	}
}

// pcmByText answers each request with its own text as the audio, once the
// test releases it.
type pcmByText struct {
	started chan struct{}
	release chan struct{}
}

func (p pcmByText) Synthesize(_ context.Context, text string, _ int) ([]byte, error) {
	p.started <- struct{}{}
	<-p.release
	return []byte(text), nil
}

// A meeting is hundreds of requests, so they are asked several at once, and
// the audio is still joined in the transcript's order.
func TestSpeaker_SpeakTurns_AsksSeveralAtOnceAndJoinsInOrder(t *testing.T) {
	synth := pcmByText{started: make(chan struct{}, 3), release: make(chan struct{})}
	go func() {
		for range 3 {
			select {
			case <-synth.started:
			case <-time.After(time.Second):
				t.Error("requests were asked one at a time")
				close(synth.release)
				return
			}
		}
		close(synth.release)
	}()
	turns := []app.Turn{{Speaker: "Ana", Text: "aa"}, {Speaker: "Ben", Text: "bb"}, {Speaker: "Ana", Text: "cc"}}
	wav, err := app.NewSpeaker(synth).SpeakTurns(context.Background(), turns, app.Cast{})
	if err != nil {
		t.Fatalf("SpeakTurns() error = %v", err)
	}
	if pcm := strings.ReplaceAll(string(wav[44:]), "\x00", ""); pcm != "aabbcc" {
		t.Errorf("audio = %q, want the turns in order", pcm)
	}
}

// failsOneWaitsOnTheRest fails the request for fail at once and holds every
// other request until it is cancelled, answering the cancellation.
type failsOneWaitsOnTheRest struct {
	fail string
	err  error
}

func (f failsOneWaitsOnTheRest) Synthesize(ctx context.Context, text string, _ int) ([]byte, error) {
	if text == f.fail {
		return nil, f.err
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

// The first failure is the one reported, by its part, and it cancels the
// requests still in flight rather than waiting on them.
func TestSpeaker_SpeakTurns_FirstFailureCancelsTheRestAndNamesItsPart(t *testing.T) {
	wantErr := errors.New("provider unavailable")
	synth := failsOneWaitsOnTheRest{fail: "bb", err: wantErr}
	turns := []app.Turn{{Speaker: "Ana", Text: "aa"}, {Speaker: "Ben", Text: "bb"}, {Speaker: "Ana", Text: "cc"}}

	done := make(chan error, 1)
	go func() {
		_, err := app.NewSpeaker(synth).SpeakTurns(context.Background(), turns, app.Cast{})
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, wantErr) {
			t.Fatalf("SpeakTurns() error = %v, want it to wrap %v", err, wantErr)
		}
		if !strings.Contains(err.Error(), "part 2 of 3") {
			t.Errorf("SpeakTurns() error = %q, want it to name the part that failed", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("SpeakTurns() waited on the other requests instead of cancelling them")
	}
}

func TestSpeaker_Speak_SpeaksEveryPartInTheDrawnVoice(t *testing.T) {
	first := strings.TrimSpace(strings.Repeat("alpha ", 300))
	second := strings.TrimSpace(strings.Repeat("beta ", 300))
	synth := &fakeSynth{pcm: make([]byte, 100)}
	var asked []int
	draw := func(n int) int { asked = append(asked, n); return 4 }

	if _, err := app.NewSpeaker(synth, app.WithVoiceDraw(draw)).Speak(context.Background(), first+"\n\n"+second); err != nil {
		t.Fatalf("Speak: %v", err)
	}

	if len(asked) != 1 || asked[0] != 2*app.VoicesPerRegister {
		t.Errorf("drew %v, want one draw from %d voices", asked, 2*app.VoicesPerRegister)
	}
	if len(synth.voices) != 2 || synth.voices[0] != 4 || synth.voices[1] != 4 {
		t.Errorf("parts spoken in voices %v, want [4 4]", synth.voices)
	}
}

func TestSpeaker_Speak_VariesTheVoiceAcrossCallsByDefault(t *testing.T) {
	synth := &fakeSynth{pcm: make([]byte, 100)}
	speaker := app.NewSpeaker(synth)
	seen := map[int]bool{}
	// 64 calls drawing the same voice from six happens with probability
	// 6^-63: never, in practice.
	for range 64 {
		if _, err := speaker.Speak(context.Background(), "Hello."); err != nil {
			t.Fatalf("Speak: %v", err)
		}
	}
	for _, v := range synth.voices {
		if v < 0 || v >= 2*app.VoicesPerRegister {
			t.Fatalf("voice %d is outside the %d stock voices", v, 2*app.VoicesPerRegister)
		}
		seen[v] = true
	}
	if len(seen) < 2 {
		t.Errorf("every call spoke in voice %v, want the default to vary", seen)
	}
}

func TestSpeaker_SpeakTurns_ClonesAKnownSpeakerByFirstNameOrAddress(t *testing.T) {
	cloner := &fakeCloner{}
	_, err := app.NewSpeaker(&fakeSynth{pcm: []byte{1, 2}}).SpeakTurns(context.Background(), []app.Turn{
		{Speaker: "Bruno", Text: "Hello."},
		{Speaker: "raffi.levi@singular.vc", Text: "Hi."},
	}, app.Cast{Cloner: cloner, References: map[string][]byte{
		"Bruno Steinkraus": []byte("bruno"),
		"Raffi Levi":       []byte("raffi"),
	}})
	if err != nil {
		t.Fatalf("SpeakTurns() error = %v", err)
	}
	if got := fmt.Sprint(slices.Sorted(slices.Values(cloner.refs))); got != "[bruno raffi]" {
		t.Errorf("cloned with %v, want Bruno's by first name and Raffi's by address", got)
	}
}
