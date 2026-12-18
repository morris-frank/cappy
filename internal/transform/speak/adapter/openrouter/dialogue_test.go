package openrouter

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	speakapp "github.com/morris-frank/cappy/internal/transform/speak/app"
)

func TestSpeakDialogue_SendsEveryTurnInItsVoiceAndAnswersSpeaksRate(t *testing.T) {
	var got dialogueRequest
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.Header().Set("Content-Type", "audio/pcm;rate=44100;channels=1")
		_, _ = w.Write(make([]byte, 2*44100))
	})
	pcm, err := client.SpeakDialogue(context.Background(), RevoiceModels[0], []speakapp.VoicedTurn{{Text: "Hi.", Voice: "f"}, {Text: "Hello.", Voice: "m"}})
	if err != nil {
		t.Fatalf("SpeakDialogue() error = %v", err)
	}
	want := []dialogueTurn{{Text: "Hi.", Voice: "f"}, {Text: "Hello.", Voice: "m"}}
	if got.Model != RevoiceModels[0] || got.Voice != "f" || got.ResponseFormat != "pcm" || len(got.Input) != 2 || got.Input[0] != want[0] || got.Input[1] != want[1] {
		t.Errorf("request = %+v, want both turns in their voices, PCM", got)
	}
	if len(pcm) != 2*speakapp.SampleRate {
		t.Errorf("len(pcm) = %d, want a second at 24 kHz", len(pcm))
	}
}
