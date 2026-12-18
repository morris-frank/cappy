package app_test

import (
	"errors"
	"testing"

	llmapp "github.com/morris-frank/cappy/internal/llm/app"
)

func TestRegisterAnswersOnlyAConfidentRegister(t *testing.T) {
	for _, tc := range []struct {
		decider *fakeDecider
		want    string
	}{
		{&fakeDecider{choice: "FEMALE", confidence: 0.9}, "female"},
		{&fakeDecider{choice: "MALE", confidence: 0.9}, "male"},
		{&fakeDecider{choice: "UNSURE", confidence: 0.9}, ""},
		{&fakeDecider{choice: "MALE", confidence: 0.3}, ""},
		{&fakeDecider{err: errors.New("no key")}, ""},
	} {
		if got := llmapp.NewRegisterJudge(tc.decider).Register(t.Context(), " Ana Lopez "); got != tc.want {
			t.Errorf("Register() with %+v = %q, want %q", tc.decider, got, tc.want)
		}
		if tc.decider.words != "Ana Lopez" {
			t.Errorf("the model saw %q, want the name alone", tc.decider.words)
		}
	}
}
