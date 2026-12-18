package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/morris-frank/cappy/internal/gen/contract/runenvelope"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/secrets"
)

// failingCompleter is a model that declined.
type failingCompleter struct{ called bool }

func (f *failingCompleter) Complete(context.Context, string, string) (string, error) {
	f.called = true
	return "", errors.New("openrouter: 502")
}

// countingSynthesizer records whether speech was asked for at all.
type countingSynthesizer struct {
	fakeSynthesizer
	calls *int
}

func (c countingSynthesizer) Synthesize(ctx context.Context, text string, voice int) ([]byte, error) {
	*c.calls++
	return c.fakeSynthesizer.Synthesize(ctx, text, voice)
}

func explainKeys(t *testing.T) {
	t.Helper()
	t.Setenv("CAPPY_OPENROUTER_API_KEY", "llm-key")
}

func TestAPIExplain_AnswersTheAudioAndRecordsOneRunWithNoArtifact(t *testing.T) {
	store := clitest.IsolatedStore(t)
	explainKeys(t)
	completer := &fakeCompleter{answer: "Here is what the report says."}
	withCompleter(t, completer)
	withFakeSynthesizer(t, fakeSynthesizer{pcm: []byte{1, 2, 3, 4}})

	audio, filename, _, err := apiExplanation{}.Explain(t.Context(), "", "## done\n| a |")
	if err != nil {
		t.Fatalf("Explain: %v", err)
	}
	if len(audio) == 0 || filename != "explanation.wav" {
		t.Fatalf("audio %d bytes as %q, want a WAV", len(audio), filename)
	}
	if completer.message != "## done\n| a |" {
		t.Errorf("the model saw %q, want the chat's text", completer.message)
	}
	env := clitest.ReadOnlyRun(t, store)
	if env.Tool != "mario explain" || env.Status != runenvelope.RunEnvelopeStatusCompleted {
		t.Errorf("run = %s %s, want one completed cappy explain", env.Tool, env.Status)
	}
	if len(env.Outputs) != 0 {
		t.Errorf("Outputs = %+v, want none: cappy takes no custody of what it sends to a chat", env.Outputs)
	}
	if _, err := os.Stat(filepath.Join(store, "explanations")); !errors.Is(err, os.ErrNotExist) {
		t.Error("chat's explanation wrote under the data root")
	}
}

func TestAPIExplain_AnswersTheRewriteItSpoke(t *testing.T) {
	clitest.IsolatedStore(t)
	explainKeys(t)
	withCompleter(t, &fakeCompleter{answer: "Here is what the report says."})
	withFakeSynthesizer(t, fakeSynthesizer{pcm: []byte{1, 2, 3, 4}})

	audio, err := apiWorker{}.Explain(t.Context(), "", "## done")
	if err != nil {
		t.Fatalf("Explain: %v", err)
	}
	if audio.Script != "Here is what the report says." {
		t.Errorf("Script = %q, want the rewrite the desk prints before the path", audio.Script)
	}
}

func TestAPIExplain_NoKeyIsSaidBeforeAnyProviderIsSpent(t *testing.T) {
	for name, unset := range map[string][]string{
		"no model key": {"CAPPY_OPENROUTER_API_KEY", "OPENROUTER_API_KEY"},
	} {
		t.Run(name, func(t *testing.T) {
			clitest.IsolatedStore(t)
			t.Setenv("HOME", t.TempDir())
			explainKeys(t)
			for _, key := range unset {
				t.Setenv(key, "")
			}
			completer := &fakeCompleter{answer: "unused"}
			withCompleter(t, completer)
			calls := 0
			withFakeSynthesizer(t, countingSynthesizer{calls: &calls})

			if _, _, _, err := (apiExplanation{}).Explain(t.Context(), "", "a report"); !errors.Is(err, secrets.ErrNotFound) {
				t.Fatalf("Explain error = %v, want secrets.ErrNotFound", err)
			}
			if completer.message != "" || calls != 0 {
				t.Error("a provider was spent before every key was known to be there")
			}
		})
	}
}

func TestAPIExplain_ADeclinedRewriteSpeaksNothing(t *testing.T) {
	store := clitest.IsolatedStore(t)
	explainKeys(t)
	withCompleter(t, &failingCompleter{})
	calls := 0
	withFakeSynthesizer(t, countingSynthesizer{fakeSynthesizer: fakeSynthesizer{pcm: []byte{1}}, calls: &calls})

	if _, _, _, err := (apiExplanation{}).Explain(t.Context(), "", "a report"); err == nil {
		t.Fatal("Explain error = nil; the raw text is not an explanation")
	}
	if calls != 0 {
		t.Error("the raw text was spoken after the rewrite declined")
	}
	if env := clitest.ReadOnlyRun(t, store); env.Status != runenvelope.RunEnvelopeStatusFailed {
		t.Errorf("Status = %q, want failed", env.Status)
	}
}
