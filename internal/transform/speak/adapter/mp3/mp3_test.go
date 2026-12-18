package mp3_test

import (
	"encoding/binary"
	"testing"

	"github.com/morris-frank/cappy/internal/transform/speak/adapter/mp3"
)

// wav is speak's WAV: a 44-byte header over 24 kHz mono 16-bit PCM.
func wav(samples int) []byte {
	b := make([]byte, 44+2*samples)
	copy(b, "RIFF")
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint16(b[22:], 1)
	binary.LittleEndian.PutUint32(b[24:], 24000)
	binary.LittleEndian.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	binary.LittleEndian.PutUint32(b[40:], uint32(2*samples))
	return b
}

func TestFromWAV_IsMPEGFramesAboutAThirdItsSize(t *testing.T) {
	in := wav(24000 * 2)
	out, err := mp3.FromWAV(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) < 2 || out[0] != 0xFF || out[1]&0xE0 != 0xE0 {
		t.Fatalf("FromWAV() starts % x, want an MPEG frame sync", out[:min(len(out), 4)])
	}
	if len(out) > len(in)/2 {
		t.Errorf("FromWAV() = %d bytes from %d, want it smaller", len(out), len(in))
	}
}

func TestFromWAV_RefusesWhatIsNotSpeaksWAV(t *testing.T) {
	if _, err := mp3.FromWAV([]byte("not audio")); err == nil {
		t.Error("FromWAV() error = nil, want a refusal")
	}
}
