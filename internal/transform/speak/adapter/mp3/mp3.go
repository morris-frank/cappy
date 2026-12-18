// Package mp3 encodes speak's WAV as MP3, for a desk that keeps a meeting's
// audio: a third of the WAV's size at shine's fixed 128 kbps. It is pure Go
// (github.com/braheezy/shine-mp3, LGPL-2, the operator's 2026-10-29 choice
// over keeping WAV or converting on a Mac); Go has no encoder of its own, and
// the providers cannot answer MP3 alike: Gemini refuses it, and the others
// differ in bitrate and sample rate.
package mp3

import (
	"bytes"
	"encoding/binary"
	"errors"

	shine "github.com/braheezy/shine-mp3/pkg/mp3"
)

// FromWAV encodes a WAV whose 44-byte header speak wrote: mono, 16-bit PCM.
func FromWAV(wav []byte) ([]byte, error) {
	if len(wav) < 44 || string(wav[:4]) != "RIFF" || string(wav[8:12]) != "WAVE" ||
		binary.LittleEndian.Uint16(wav[22:]) != 1 || binary.LittleEndian.Uint16(wav[34:]) != 16 {
		return nil, errors.New("mp3: not speak's mono 16-bit WAV")
	}
	rate := int(binary.LittleEndian.Uint32(wav[24:]))
	pcm := make([]int16, (len(wav)-44)/2)
	for i := range pcm {
		pcm[i] = int16(binary.LittleEndian.Uint16(wav[44+2*i:]))
	}
	var out bytes.Buffer
	if err := shine.NewEncoder(rate, 1).Write(&out, pcm); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
