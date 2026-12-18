package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"

	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	llmapp "github.com/morris-frank/cappy/internal/llm/app"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	"github.com/morris-frank/cappy/internal/platform/provenance"
	searchapp "github.com/morris-frank/cappy/internal/search/app"
	searchdomain "github.com/morris-frank/cappy/internal/search/domain"
)

// summaryCompleter answers each reader's summary by what it was sent, so a
// test can tell which documents reached the model for whom.
type summaryCompleter struct {
	mu   *sync.Mutex
	sent *[]string
	err  error
}

func (summaryCompleter) Model() string { return "anthropic/claude-haiku-4.5" }

func (c summaryCompleter) Complete(_ context.Context, _, message string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	*c.sent = append(*c.sent, message)
	if c.err != nil {
		return "", c.err
	}
	if strings.Contains(message, "nitrogen with ada") {
		return "- ADA-SUMMARY", nil
	}
	return "- BOB-SUMMARY", nil
}

func useSummaryCompleter(t *testing.T, err error) *[]string {
	t.Helper()
	t.Setenv("CAPPY_OPENROUTER_API_KEY", "key")
	var sent []string
	previous := newCompleter
	newCompleter = func(string) llmapp.Completer { return summaryCompleter{mu: &sync.Mutex{}, sent: &sent, err: err} }
	t.Cleanup(func() { newCompleter = previous })
	return &sent
}

const summaryConfig = "[search]\npublic = [\"slack\"]\n\n[summaries]\nreaders = [\"ada@acme.example\", \"bob@acme.example\"]\n"

// The hosted pass builds each listed reader's summary over what MayRead
// grants them and nothing public by configuration; serve shows it to that
// reader alone, marked inferred, and a reader never sees a summary built over
// a meeting they could not open.
func TestAReaderNeverSeesASummaryBuiltOverAMeetingTheyCouldNotOpen(t *testing.T) {
	adaMeeting, bobMeeting := seedTeam(t, summaryConfig)
	sent := useSummaryCompleter(t, nil)

	if err := hostedPass(t.Context(), &cobra.Command{}, nil, io.Discard, io.Discard); err != nil {
		t.Fatalf("the hosted pass: %v", err)
	}
	if len(*sent) != 2 {
		t.Fatalf("the model was asked %d times, want once per reader", len(*sent))
	}
	for _, message := range *sent {
		ada, bob := strings.Contains(message, "nitrogen with ada"), strings.Contains(message, "nitrogen with bob")
		if ada == bob || strings.Contains(message, "nitrogen in slack") || bob && strings.Contains(message, "hubspot") {
			t.Errorf("a reader's summary was built over %q, more than MayRead grants one reader", message)
		}
	}

	keys := newIAPKeys(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	addr := startServeWith(t, corpusServeOptions{iapKeysURL: keys.url})

	for who, want := range map[string]string{"ada@acme.example": "ADA-SUMMARY", "bob@acme.example": "BOB-SUMMARY", "eve@acme.example": ""} {
		_, _, page := pageGet(t, addr, "/", keys.assertion(t, who))
		for _, summary := range []string{"ADA-SUMMARY", "BOB-SUMMARY"} {
			if got := strings.Contains(page, summary); got != (summary == want) {
				t.Errorf("%s's page shows %s = %t, want %t", who, summary, got, summary == want)
			}
		}
		if got := strings.Contains(page, "Inferred by a model"); got != (want != "") {
			t.Errorf("%s's page marks a summary inferred = %t, want %t", who, got, want != "")
		}
	}

	// A summary stored for ada citing bob's meeting — however it got there —
	// is hidden from her whole.
	store := localfs.New(os.Getenv("CAPPY_DATA_DIR"))
	forged := searchapp.Record{Summary: searchdomain.Summary{Reader: "ada@acme.example", Inferred: true, Text: "- FORGED", Inputs: []searchdomain.Input{
		{Source: "teams", Title: "nitrogen with ada", Locator: adaMeeting},
		{Source: "teams", Title: "nitrogen with bob", Locator: bobMeeting},
	}}}
	if err := (summaryStore{store}).Save(t.Context(), forged); err != nil {
		t.Fatal(err)
	}
	if _, _, page := pageGet(t, addr, "/", keys.assertion(t, "ada@acme.example")); strings.Contains(page, "FORGED") || strings.Contains(page, "Inferred by a model") {
		t.Error("ada's page shows a summary built over bob's meeting")
	}
}

func TestADeclinedModelLeavesTheLastSummaryInPlace(t *testing.T) {
	seedTeam(t, summaryConfig)
	useSummaryCompleter(t, nil)
	if err := summariseReaders(t.Context(), io.Discard); err != nil {
		t.Fatal(err)
	}
	store := summaryStore{localfs.New(os.Getenv("CAPPY_DATA_DIR"))}
	last, _, _ := store.Load(t.Context(), "ada@acme.example")

	// A changed corpus asks again, and a refusal writes nothing.
	storeConversation(t, os.Getenv("CAPPY_DATA_DIR"), intakedomain.SourceKindHubSpot, "hubspot/threads/8/messages/3", `{"text":"potash"}`,
		func(a *intakedomain.Association) {
			a.Participants = []intakedomain.Participant{{DisplayName: "Ada", Handle: "ada@acme.example", Role: "recipient"}}
		})
	sent := useSummaryCompleter(t, io.ErrUnexpectedEOF)
	if err := summariseReaders(t.Context(), io.Discard); err != nil {
		t.Fatalf("a declined summary failed the pass: %v", err)
	}
	now, _, _ := store.Load(t.Context(), "ada@acme.example")
	before, _ := json.Marshal(last)
	after, _ := json.Marshal(now)
	if len(*sent) == 0 || string(before) != string(after) || last.Text != "- ADA-SUMMARY" {
		t.Errorf("ada's summary is %s after %d declined asks, want %s untouched", after, len(*sent), before)
	}
}

func TestNoListedReaderOrNoKeyIsSummariesNotConsulted(t *testing.T) {
	seedTeam(t, "[search]\npublic = [\"slack\"]\n")
	sent := useSummaryCompleter(t, nil)
	if err := summariseReaders(t.Context(), io.Discard); err != nil || len(*sent) != 0 {
		t.Errorf("no [summaries] readers = %v after %d asks, want nothing asked", err, len(*sent))
	}

	seedTeam(t, summaryConfig)
	t.Setenv("CAPPY_OPENROUTER_API_KEY", "")
	t.Setenv("OPENROUTER_API_KEY", "")
	if err := summariseReaders(t.Context(), io.Discard); err != nil || len(*sent) != 0 {
		t.Errorf("no key = %v after %d asks, want nothing asked", err, len(*sent))
	}
	if _, held, _ := (summaryStore{localfs.New(os.Getenv("CAPPY_DATA_DIR"))}).Load(t.Context(), "ada@acme.example"); held {
		t.Error("a summary was stored with no model to ask")
	}
}

// The hosted job has no config.toml, so CAPPY_SUMMARIES_READERS names its
// readers, and wins over [summaries] readers wherever both are set.
func TestTheEnvironmentsReadersWinOverConfig(t *testing.T) {
	for _, tc := range []struct {
		name, config, env string
		want              []string
	}{
		{"env over file", summaryConfig, " bob@acme.example ,", []string{"bob@acme.example"}},
		{"file alone", summaryConfig, "", []string{"ada@acme.example", "bob@acme.example"}},
		{"neither", "[search]\npublic = [\"slack\"]\n", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seedTeam(t, tc.config)
			t.Setenv(envSummariesReaders, tc.env)
			useSummaryCompleter(t, nil)
			if err := summariseReaders(t.Context(), io.Discard); err != nil {
				t.Fatal(err)
			}
			store := summaryStore{localfs.New(os.Getenv("CAPPY_DATA_DIR"))}
			var got []string
			for _, reader := range []string{"ada@acme.example", "bob@acme.example"} {
				if _, held, _ := store.Load(t.Context(), reader); held {
					got = append(got, reader)
				}
			}
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Errorf("summarised %v, want %v", got, tc.want)
			}
		})
	}
}

// The object a summary is kept in names the model that wrote it, so the
// bucket says what its summaries are to anybody who reads it outside cappy.
func TestAStoredSummaryNamesTheModelThatWroteIt(t *testing.T) {
	seedTeam(t, summaryConfig)
	useSummaryCompleter(t, nil)
	if err := summariseReaders(t.Context(), io.Discard); err != nil {
		t.Fatal(err)
	}
	object, err := localfs.New(os.Getenv("CAPPY_DATA_DIR")).Get(t.Context(), summaryKey("ada@acme.example"))
	if err != nil {
		t.Fatal(err)
	}
	var kept struct{ Provenance provenance.Block }
	if err := json.Unmarshal(object.Data, &kept); err != nil {
		t.Fatal(err)
	}
	if got := kept.Provenance; got.Claim != provenance.Inferred || got.Model != "anthropic/claude-haiku-4.5" || got.PromptVersion == "" || len(got.Inputs) == 0 {
		t.Errorf("the stored summary's provenance = %+v, want the model, its prompt and the inputs", got)
	}
}
