package openrouter

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"math"
	"net/http"
	"testing"
)

func TestClone_SendsTheReferenceAndAnswersSpeaksRate(t *testing.T) {
	var got cloneRequest
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.Header().Set("Content-Type", "audio/pcm;rate=44100;channels=1")
		_, _ = w.Write(make([]byte, 2*44100))
	})
	pcm, err := client.Clone(context.Background(), "hello", []byte("RIFF"))
	if err != nil {
		t.Fatalf("Clone() error = %v", err)
	}
	if got.Model != CloneModel || got.Input != "hello" || got.ResponseFormat != "pcm" {
		t.Errorf("request = %+v, want the clone model asked for PCM", got)
	}
	if len(got.InputReferences) != 1 || got.InputReferences[0].InputAudio.Data != "data:audio/wav;base64,UklGRg==" {
		t.Errorf("references = %+v, want the WAV as one data URI", got.InputReferences)
	}
	if len(pcm) != 2*24000 {
		t.Errorf("len(pcm) = %d, want a second at 24 kHz", len(pcm))
	}
}

func TestResample_KeepsAToneAndDropsWhatTheLowerRateCannotHold(t *testing.T) {
	tone := func(hz float64, rate, n int) []byte {
		b := make([]byte, 2*n)
		for i := range n {
			binary.LittleEndian.PutUint16(b[2*i:], uint16(int16(10000*math.Sin(2*math.Pi*hz*float64(i)/float64(rate)))))
		}
		return b
	}
	rms := func(b []byte) float64 {
		var sum float64
		n := len(b)/2 - 200
		for i := 100; i < n; i++ {
			v := float64(int16(binary.LittleEndian.Uint16(b[2*i:])))
			sum += v * v
		}
		return math.Sqrt(sum / float64(n-100))
	}
	kept := resample(tone(1000, 44100, 44100), 44100, 24000)
	want := tone(1000, 24000, 24000)
	var worst float64
	for i := 100; i < len(want)/2-100; i++ {
		d := math.Abs(float64(int16(binary.LittleEndian.Uint16(kept[2*i:]))) - float64(int16(binary.LittleEndian.Uint16(want[2*i:]))))
		worst = math.Max(worst, d)
	}
	if worst > 300 {
		t.Errorf("a 1 kHz tone differs by up to %.0f of 10000 after resampling, want it kept", worst)
	}
	if r := rms(resample(tone(16000, 44100, 44100), 44100, 24000)); r > 500 {
		t.Errorf("a 16 kHz tone has RMS %.0f after resampling to 24 kHz, want it filtered rather than aliased", r)
	}
}
