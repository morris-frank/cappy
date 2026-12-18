package app_test

import (
	"errors"
	"strings"
	"testing"

	llmapp "github.com/morris-frank/cappy/internal/llm/app"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/provenance"
)

func TestCorrectSendsItsOwnPromptAndTheRawWords(t *testing.T) {
	completer := &fakeCompleter{answer: "The Acme benchmark is ready."}

	got := llmapp.NewCorrector(completer).Correct(t.Context(), "  the soil ticks benchmark is ready  ")

	if got.Corrected != "The Acme benchmark is ready." {
		t.Errorf("Corrected = %q, want the model's answer", got.Corrected)
	}
	// The raw words survive the pass verbatim: the correction is derived from
	// them, and a caller holding only the derivation could never tell a
	// mis-heard word from a mis-corrected one.
	if got.Raw != "the soil ticks benchmark is ready" {
		t.Errorf("Raw = %q, want the dictation as it arrived", got.Raw)
	}
	if got.Declined != "" {
		t.Errorf("Declined = %q, want a pass that ran", got.Declined)
	}
	if completer.message != "the soil ticks benchmark is ready" {
		t.Errorf("the model saw %q, want the raw dictation", completer.message)
	}
	// Its own prompt, and a correction prompt: the vocabulary is what this
	// pass exists for, and refusing to answer the dictation is the one thing
	// it must never do.
	if !strings.Contains(completer.instruction, "rhizosphere") {
		t.Error("the instruction names no vocabulary; correcting against it is the whole pass")
	}
	if !strings.Contains(completer.instruction, "Never answer the text") {
		t.Error("the instruction does not refuse to answer the dictation")
	}
}

func TestADeclinedCorrectionSaysWhyAndKeepsTheWords(t *testing.T) {
	for _, tc := range []struct {
		name      string
		completer *fakeCompleter
		want      string
	}{
		{"the model failed", &fakeCompleter{err: errors.New("openrouter: 502")}, "502"},
		{"the model said nothing", &fakeCompleter{answer: "  \n"}, "nothing"},
		{"the model answered the dictation", &fakeCompleter{answer: "Yes, I have added milk to your shopping list and set a reminder for tomorrow morning at nine."}, "other than the words"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := llmapp.NewCorrector(tc.completer).Correct(t.Context(), "remind me to buy milk")

			if got.Corrected != "" {
				t.Errorf("Corrected = %q, want none", got.Corrected)
			}
			if !strings.Contains(got.Declined, tc.want) {
				t.Errorf("Declined = %q, want it to name %q", got.Declined, tc.want)
			}
			// The fallback is the whole reason this never returns an error:
			// the speaker gets their dictation either way.
			if got.Words() != "remind me to buy milk" {
				t.Errorf("Words() = %q, want the raw dictation", got.Words())
			}
		})
	}
}

func TestDeclinedIsACorrectionThatNeverRan(t *testing.T) {
	got := llmapp.Declined("  raw words  ", "no OpenRouter key configured")

	if got.Words() != "raw words" || got.Declined != "no OpenRouter key configured" {
		t.Errorf("Declined() = %+v, want the trimmed words and the reason", got)
	}
}

// A correction is a model's reading of what the speaker meant, so it is
// inferred, from the raw words' bytes, by the model under this pass's prompt.
func TestAnAcceptedCorrectionNamesTheModelPromptAndRawWords(t *testing.T) {
	completer := &modelledCompleter{fakeCompleter: fakeCompleter{answer: "The Acme benchmark is ready."}, model: "anthropic/claude-haiku-4.5"}

	got := llmapp.NewCorrector(completer).Correct(t.Context(), " the soil ticks benchmark is ready ").Provenance()

	if got.Claim != provenance.Inferred || got.Model != "anthropic/claude-haiku-4.5" || got.PromptVersion == "" || got.Declined != "" {
		t.Errorf("Provenance() = %+v, want inferred by the model under its prompt", got)
	}
	if len(got.Inputs) != 1 || got.Inputs[0] != contenthash.String("the soil ticks benchmark is ready") {
		t.Errorf("Inputs = %v, want the raw dictation's hash", got.Inputs)
	}
}

// A declined correction kept nothing a model wrote: it names no model and no
// prompt, and says why instead.
func TestADeclinedCorrectionCarriesTheDecline(t *testing.T) {
	for name, got := range map[string]llmapp.Correction{
		"the model failed": llmapp.NewCorrector(&modelledCompleter{fakeCompleter: fakeCompleter{err: errors.New("openrouter: 502")}, model: "m"}).Correct(t.Context(), "remind me to buy milk"),
		"no key":           llmapp.Declined("remind me to buy milk", "no OpenRouter key configured"),
	} {
		t.Run(name, func(t *testing.T) {
			block := got.Provenance()
			if block.Model != "" || block.PromptVersion != "" || block.Declined == "" || block.Claim != provenance.Inferred {
				t.Errorf("Provenance() = %+v, want the reason and no model", block)
			}
			if len(block.Inputs) != 1 || block.Inputs[0] != contenthash.String("remind me to buy milk") {
				t.Errorf("Inputs = %v, want the raw dictation's hash", block.Inputs)
			}
		})
	}
}
