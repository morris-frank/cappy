package domain

import (
	"slices"
	"strings"
	"testing"
)

func TestChunksMergeSectionsAndTurnsUpToTheLimit(t *testing.T) {
	note := "---\ntitle: \"x\"\nparticipants:\n  - \"Mara\"\n---\n\n<!-- mario:begin -->\n# Trial review\n\n" +
		"**Mara Fraser** · 00:00:01–00:00:04\nThe lower block responded.\n\n" +
		"**Tess Vos** · 00:00:04–00:01:05\nOnly where phosphorus was low.\n<!-- mario:end -->\n"
	got := Chunks(note)
	want := "# Trial review\n\n**Mara Fraser** · 00:00:01–00:00:04\nThe lower block responded.\n\n**Tess Vos** · 00:00:04–00:01:05\nOnly where phosphorus was low."
	if len(got) != 1 || got[0] != want {
		t.Fatalf("Chunks = %q, want one chunk %q: frontmatter and the fence are no passage, and small turns merge", got, want)
	}
}

func TestChunksSplitAtPassagesWithoutOverlap(t *testing.T) {
	turn := func(who string) string { return "**" + who + "**\n" + strings.Repeat("word ", 300) }
	doc := turn("A") + "\n\n" + turn("B") + "\n\n## Section\n\n" + strings.Repeat("x", 200)
	got := Chunks(doc)
	if len(got) != 2 {
		t.Fatalf("Chunks made %d chunks, want 2: two ~1500-character turns cannot share one", len(got))
	}
	if !strings.HasPrefix(got[0], "**A**") || !strings.HasPrefix(got[1], "**B**") || !strings.Contains(got[1], "## Section") {
		t.Fatalf("Chunks = %q: each turn opens its own chunk, and the short section merges into the second", got)
	}
	if strings.Contains(got[1], "**A**") {
		t.Fatalf("Chunks overlapped: %q", got[1])
	}
}

func TestChunksCutAnOversizedPassageAndNeverARune(t *testing.T) {
	long := "# One\n\n" + strings.Repeat("ä", ChunkLimit) // two bytes a rune: one line of 4000 bytes
	got := Chunks(long)
	var total int
	for _, chunk := range got {
		if len(chunk) > ChunkLimit {
			t.Fatalf("a chunk of %d bytes exceeds ChunkLimit", len(chunk))
		}
		if !strings.HasPrefix(strings.TrimPrefix(chunk, "# One\n\n"), "ä") && chunk != "# One" {
			t.Fatalf("chunk %q starts mid-rune", chunk[:4])
		}
		total += strings.Count(chunk, "ä")
	}
	if total != ChunkLimit {
		t.Fatalf("Chunks kept %d of %d runes", total, ChunkLimit)
	}
}

func TestChunksAreDeterministicAndEmptyForNoWords(t *testing.T) {
	doc := "# A\n\none\n\n# B\n\ntwo\n"
	if a, b := strings.Join(Chunks(doc), "|"), strings.Join(Chunks(doc), "|"); a != b {
		t.Fatalf("Chunks differed between calls: %q, %q", a, b)
	}
	if got := Chunks("---\ntitle: x\n---\n\n<!-- mario:begin -->\n"); len(got) != 0 {
		t.Fatalf("Chunks = %q, want none", got)
	}
}

func TestChunksWithinCutsToItsOwnLimitAndLeavesChunksAlone(t *testing.T) {
	turn := func(who string) string { return "**" + who + "**\n" + strings.Repeat("word ", 150) }
	doc := turn("A") + "\n\n" + turn("B") + "\n\n" + strings.Repeat("ä", 700)
	within := ChunksWithin(doc, 1000)
	for _, chunk := range within {
		if len(chunk) > 1000 {
			t.Fatalf("a chunk of %d bytes exceeds the limit of 1000", len(chunk))
		}
	}
	if len(within) != 4 {
		t.Fatalf("ChunksWithin(1000) made %d chunks, want 4: two ~750-byte turns apart, and a 1400-byte line cut in two", len(within))
	}
	if got := Chunks(doc); len(got) != 2 {
		t.Fatalf("Chunks made %d chunks, want 2: ChunkLimit's index is not this one's", len(got))
	}
}

func TestTurnsSplitsWhatWasSaidFromWhoSaidIt(t *testing.T) {
	passage := "# Trial review\n\n**Mara Fraser** · 00:00:01–00:00:04\nTess thinks the lower block responded.\n\n" +
		"**Tess Vos**\nOnly where **phosphorus** was low.\n\n**Mara Fraser** · 00:00:09–00:00:12\nAgreed."
	body, speakers := Turns(passage)
	if want := "# Trial review\n\nTess thinks the lower block responded.\n\nOnly where **phosphorus** was low.\n\nAgreed."; body != want {
		t.Errorf("body = %q, want %q: a turn's label is no word anybody said", body, want)
	}
	if want := []string{"Mara Fraser", "Tess Vos"}; !slices.Equal(speakers, want) {
		t.Errorf("speakers = %q, want %q, each once in the order first heard", speakers, want)
	}
}
