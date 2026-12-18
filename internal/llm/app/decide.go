package app

import (
	"context"
	"fmt"
)

// Decider answers one choice question about words: criteria maps each offered
// choice to what it means, and the answer is always one of its keys with the
// model's confidence in it. The Router and the KnowledgeJudge ask through it
// rather than through Completer, because a pass whose answer decides where an
// agent starts should receive a choice it offered, not text it searches for a
// word.
type Decider interface {
	Decide(ctx context.Context, instructions, words string, criteria map[string]string) (choice string, confidence float64, err error)
}

// MinDecisionConfidence is the confidence under which a decision is declined
// into the pass's fallback. It is a stated guess, not a measurement: 0.8 was
// chosen before any corpus of routed dictations existed, the one real call
// made while wiring this answered a clear instruction at 0.48, and the
// operator lowered it to 0.65 on 2026-09-25 so fewer clear decisions decline.
const MinDecisionConfidence = 0.65

// decide asks d and returns the choice, or why no choice stands. A failed
// call and an unconfident answer are the same outcome to both callers: their
// fallback, with a reason a person can read.
func decide(ctx context.Context, d Decider, instructions, words string, criteria map[string]string) (string, string) {
	choice, confidence, err := d.Decide(ctx, instructions, words, criteria)
	if err != nil {
		return "", err.Error()
	}
	if confidence < MinDecisionConfidence {
		return "", fmt.Sprintf("the model was %.0f%% confident in %s, under the %.0f%% threshold", confidence*100, choice, MinDecisionConfidence*100)
	}
	return choice, ""
}
