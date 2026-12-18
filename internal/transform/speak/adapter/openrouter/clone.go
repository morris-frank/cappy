package openrouter

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"math"

	speakapp "github.com/morris-frank/cappy/internal/transform/speak/app"
)

// CloneModel is the model that speaks in a person's own voice, cloned from a
// reference recording sent with every request: Fish Audio S2.1 Pro, measured
// on 2026-11-01 to answer "pcm" (and "mp3", never "wav") at 44.1 kHz mono.
const CloneModel = "fish-audio/s2.1-pro"

type cloneRequest struct {
	Model           string      `json:"model"`
	Input           string      `json:"input"`
	ResponseFormat  string      `json:"response_format"`
	InputReferences []reference `json:"input_references"`
}

type reference struct {
	Type       string     `json:"type"`
	InputAudio inputAudio `json:"input_audio"`
}

type inputAudio struct {
	Data string `json:"data"`
}

// Clone speaks text in the voice of wav, a WAV recording of one person, and
// returns PCM at speakapp.SampleRate. No delivery instruction is sent: the
// reference carries the voice, and a style instruction fights it.
func (c *Client) Clone(ctx context.Context, text string, wav []byte) ([]byte, error) {
	pcm, rate, err := c.speak(ctx, cloneRequest{
		Model:          CloneModel,
		Input:          text,
		ResponseFormat: format,
		InputReferences: []reference{{Type: "input_audio", InputAudio: inputAudio{
			Data: "data:audio/wav;base64," + base64.StdEncoding.EncodeToString(wav),
		}}},
	})
	if err != nil {
		return nil, err
	}
	return resample(pcm, rate, speakapp.SampleRate), nil
}

// resampleTaps is half the windowed-sinc kernel's width, in input samples.
const resampleTaps = 16

// resample converts 16-bit mono PCM from one rate to another with a
// Hann-windowed sinc, low-passed below the narrower rate's Nyquist so a
// downsampled sibilant does not alias. Go has no resampler of its own, and
// 32 taps are inaudible against a speech model's own artefacts.
func resample(pcm []byte, from, to int) []byte {
	if from == to {
		return pcm
	}
	in := len(pcm) / 2
	sample := func(i int) float64 {
		if i < 0 || i >= in {
			return 0
		}
		return float64(int16(binary.LittleEndian.Uint16(pcm[2*i:]))) //nolint:gosec // a PCM sample is an int16's bits
	}
	step := float64(from) / float64(to)
	cutoff := math.Min(1, 1/step) * 0.95
	n := int(float64(in) / step)
	out := make([]byte, 2*n)
	for j := range n {
		t := float64(j) * step
		centre := int(t)
		var sum float64
		for k := centre - resampleTaps + 1; k <= centre+resampleTaps; k++ {
			d := t - float64(k)
			window := 0.5 + 0.5*math.Cos(math.Pi*d/resampleTaps)
			sum += sample(k) * cutoff * sinc(cutoff*d) * window
		}
		v := math.Max(math.MinInt16, math.Min(math.MaxInt16, math.Round(sum)))
		binary.LittleEndian.PutUint16(out[2*j:], uint16(int16(v))) //nolint:gosec // clamped to int16 above
	}
	return out
}

func sinc(x float64) float64 {
	if x == 0 {
		return 1
	}
	return math.Sin(math.Pi*x) / (math.Pi * x)
}
