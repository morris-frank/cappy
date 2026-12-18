package app

import (
	"testing"

	"github.com/morris-frank/cappy/internal/platform/console"
)

var triggers = []Trigger{ExplainDrop}

func TestNoTriggerReachesAnOperationThatStartsAnAgent(t *testing.T) {
	t.Parallel()
	for op := range startsAgent {
		for _, tr := range triggers {
			if Reach(tr, op) == nil {
				t.Errorf("trigger %d reached %s, which starts an agent", tr, op)
			}
		}
	}
}

func TestEveryTriggerReachesACataloguedOperation(t *testing.T) {
	t.Parallel()
	catalogue := console.Default()
	for _, tr := range triggers {
		op, err := tr.Operation()
		if err != nil {
			t.Errorf("trigger %d: %v", tr, err)
		}
		if _, ok := catalogue.Lookup(op); !ok {
			t.Errorf("trigger %d reaches %q, which is not catalogued", tr, op)
		}
	}
	for op := range startsAgent {
		if _, ok := catalogue.Lookup(op); !ok {
			t.Errorf("%q starts an agent but is not catalogued", op)
		}
	}
	if _, err := Trigger(0).Operation(); err == nil {
		t.Error("the zero trigger reached an operation")
	}
}
