package main

import (
	"context"

	"github.com/morris-frank/cappy/internal/transform/plaintext"
	speakapp "github.com/morris-frank/cappy/internal/transform/speak/app"
)

// speakScript speaks an explanation in the voices it was written for: a brief
// the model wrote as two speakers' turns in stock voices, anything else in one.
func speakScript(ctx context.Context, speaker *speakapp.Speaker, script string) ([]byte, error) {
	if turns := scriptTurns(script); turns != nil {
		return speaker.SpeakTurns(ctx, turns, speakapp.Cast{})
	}
	return speaker.Speak(ctx, script)
}

// scriptTurns reads script as turns only when every word belongs to a named
// speaker and there are at least two: a one-voice script whose sentence opens
// with "Next step:" is still one voice, and its label words are still spoken.
func scriptTurns(script string) []speakapp.Turn {
	var turns []speakapp.Turn
	names := map[string]bool{}
	for _, u := range plaintext.Parse(script) {
		if u.Speaker == plaintext.UnknownSpeaker {
			return nil
		}
		names[u.Speaker] = true
		turns = append(turns, speakapp.Turn{Speaker: u.Speaker, Text: u.Text})
	}
	if len(names) < 2 {
		return nil
	}
	return turns
}
