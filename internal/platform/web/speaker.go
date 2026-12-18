package web

import (
	"hash/fnv"
	"html/template"
	"slices"
	"strings"
)

// speakerPalette is twelve colours built on the brand text's, oklch(0.53 0.13
// 247.06): its chroma, hues 30° apart from its own, and a lightness that
// alternates between the brand's 0.53 and 0.45 so neighbouring hues differ in
// both. Both read on white and on a tag's ground. Fixed rather than a
// continuous hash: one person keeps one colour across meetings, at the price
// of two people sometimes sharing one. Pinned: reordering recolours everyone.
var speakerPalette = []template.CSS{
	"oklch(0.530 0.13 247.06)",
	"oklch(0.450 0.13 277.06)",
	"oklch(0.530 0.13 307.06)",
	"oklch(0.450 0.13 337.06)",
	"oklch(0.530 0.13 7.06)",
	"oklch(0.450 0.13 37.06)",
	"oklch(0.530 0.13 67.06)",
	"oklch(0.450 0.13 97.06)",
	"oklch(0.530 0.13 127.06)",
	"oklch(0.450 0.13 157.06)",
	"oklch(0.530 0.13 187.06)",
	"oklch(0.450 0.13 217.06)",
}

// SpeakerPalette is a copy of the colours SpeakerColour picks from.
func SpeakerPalette() []template.CSS { return slices.Clone(speakerPalette) }

// SpeakerColour is the colour every page draws a person in (the
// "speakerColour" template function): the palette slot an FNV-1a hash of the
// name, lowercased and its spacing collapsed, falls in. It is the name's
// alone, so one person reads alike in a transcript, an attendee list and a
// tag; who a name is stays the caller's to settle before it asks.
func SpeakerColour(name string) template.CSS {
	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.ToLower(strings.Join(strings.Fields(name), " "))))
	return speakerPalette[h.Sum32()%uint32(len(speakerPalette))]
}
