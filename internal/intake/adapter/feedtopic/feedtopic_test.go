package feedtopic_test

import (
	"testing"

	"github.com/morris-frank/cappy/internal/intake/adapter/feedtopic"
	"github.com/morris-frank/cappy/internal/platform/objectstore/objectstoretest"
)

// A merge keeps every sorting it was not given, and a none is held as one.
func TestAMergeKeepsWhatItWasNotGiven(t *testing.T) {
	data := objectstoretest.NewMemory()
	w := feedtopic.NewWriter(data)
	if err := w.Merge(t.Context(), map[string]feedtopic.Sorting{"feeds/a/1": {Topic: "biocontrol", PromptVersion: "p"}}); err != nil {
		t.Fatal(err)
	}
	if err := w.Merge(t.Context(), map[string]feedtopic.Sorting{"feeds/a/2": {Reason: "none", PromptVersion: "p"}}); err != nil {
		t.Fatal(err)
	}
	all, err := feedtopic.NewStore(data).All(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all["feeds/a/1"].Topic != "biocontrol" || all["feeds/a/2"].Topic != "" || all["feeds/a/2"].PromptVersion != "p" {
		t.Errorf("All() = %+v", all)
	}
}
