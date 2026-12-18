package app

import (
	"context"
	"strings"
)

// registerInstruction asks for a voice, not an identity: the answer only
// picks which of a speech model's two registers reads a transcript's turns.
const registerInstruction = `A transcript is being read aloud with a synthetic voice per speaker. Given one speaker's name as it appears in the transcript, decide which voice register most likely suits them. Choose UNSURE for a name that does not suggest one, such as initials, a role or a placeholder.`

var registerChoices = map[string]string{
	"FEMALE": "A female voice most likely suits the name.",
	"MALE":   "A male voice most likely suits the name.",
	"UNSURE": "The name does not suggest either.",
}

// RegisterJudge guesses the voice register for a speaker's name.
type RegisterJudge struct {
	decider Decider
}

// NewRegisterJudge builds a RegisterJudge over the port that answers it.
func NewRegisterJudge(decider Decider) *RegisterJudge {
	return &RegisterJudge{decider: decider}
}

// Register is "female" or "male", or "" where the model was unsure, not
// confident, or gave no answer: the caller's stock voice in either register.
func (j *RegisterJudge) Register(ctx context.Context, name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	choice, declined := decide(ctx, j.decider, registerInstruction, name, registerChoices)
	if declined != "" || choice == "UNSURE" {
		return ""
	}
	return strings.ToLower(choice)
}
