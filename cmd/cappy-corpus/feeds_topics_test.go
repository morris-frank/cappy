package main

import (
	"context"
	"errors"
	"testing"

	"github.com/morris-frank/cappy/internal/intake/adapter/feedtopic"
	llmapp "github.com/morris-frank/cappy/internal/llm/app"
	"github.com/morris-frank/cappy/internal/platform/objectstore/objectstoretest"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

type refusingDecider struct{}

func (refusingDecider) Decide(context.Context, string, string, map[string]string) (string, float64, error) {
	return "", 0, errors.New("no model in tests")
}

// The page draws only a sorting under the current topics: one under a
// reworded list is not yet sorted until a pass sorts it again.
func TestThePageDrawsOnlySortingsUnderTheCurrentTopics(t *testing.T) {
	data := objectstoretest.NewMemory()
	current := llmapp.NewFeedSorter(nil).PromptVersion()
	if err := feedtopic.NewWriter(data).Merge(t.Context(), map[string]feedtopic.Sorting{
		"feeds/a/1": {Topic: "biocontrol", Model: "m", PromptVersion: current},
		"feeds/a/2": {Topic: "market", PromptVersion: "an older list"},
	}); err != nil {
		t.Fatal(err)
	}
	got, err := pageTopics{store: feedtopic.NewStore(data)}.Topics(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got["feeds/a/1"].Topic != "biocontrol" || got["feeds/a/1"].Model != "m" {
		t.Errorf("Topics() = %+v, want the current sorting alone", got)
	}
}

// Each topic the page offers keeps llm's icon and a colour the page's sheet
// draws.
func TestEachOfferedTopicCarriesAnIconAndAColourThePageDraws(t *testing.T) {
	list := feedTopicList()
	if len(list) != len(llmapp.FeedTopics) {
		t.Fatalf("feedTopicList() has %d topics, want %d", len(list), len(llmapp.FeedTopics))
	}
	for i, topic := range list {
		if topic.Icon == "" || topic.Icon != llmapp.FeedTopics[i].Icon {
			t.Errorf("topic %s has icon %q, want llm's %q", topic.Name, topic.Icon, llmapp.FeedTopics[i].Icon)
		}
		if !corpusapp.IsTopicColour(topic.Colour) {
			t.Errorf("topic %s has colour %q, which the page's sheet does not draw", topic.Name, topic.Colour)
		}
	}
}
