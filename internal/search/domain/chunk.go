package domain

import (
	"slices"
	"strings"
)

// ChunkLimit is about how many characters one chunk carries by default: passages merge up to it, and only a single passage longer is cut.
// An index wanting shorter passages asks ChunksWithin for its own limit.
const ChunkLimit = 2000

// Chunks are the passages a semantic index embeds for one document's
// markdown: one per section, which a heading opens, or per speaker turn, which
// a bold label opening a paragraph does (the meeting note's turn grammar),
// consecutive ones merged while the merge stays within ChunkLimit, with no
// overlap. A passage over the limit is cut at line boundaries, and a line over
// it at rune boundaries. Frontmatter and a line that is only an HTML comment
// are not words anybody said, so are no passage's.
//
// The same markdown is always the same chunks, so an ordinal names one passage
// for as long as the document's hash is unchanged, and the passage itself
// need not be stored beside its embedding.
func Chunks(markdown string) []string { return ChunksWithin(markdown, ChunkLimit) }

// ChunksWithin is Chunks at limit bytes a chunk, rather than ChunkLimit's, by
// the same rule; a limit counts bytes, so a chunk holds at most limit
// characters and fewer where they are not ASCII.
func ChunksWithin(markdown string, limit int) []string {
	var chunks []string
	var current strings.Builder
	flush := func() {
		if text := strings.TrimSpace(current.String()); text != "" {
			chunks = append(chunks, text)
		}
		current.Reset()
	}
	for _, passage := range passages(markdown) {
		for _, piece := range cut(passage, limit) {
			if current.Len() > 0 && current.Len()+len("\n\n")+len(piece) > limit {
				flush()
			}
			if current.Len() > 0 {
				current.WriteString("\n\n")
			}
			current.WriteString(piece)
		}
	}
	flush()
	return chunks
}

// passages splits markdown where a section or speaker turn opens.
func passages(markdown string) []string {
	lines := strings.Split(strings.ReplaceAll(markdown, "\r\n", "\n"), "\n")
	lines = withoutFrontmatter(lines)

	var out []string
	var current []string
	flush := func() {
		if text := strings.TrimSpace(strings.Join(current, "\n")); text != "" {
			out = append(out, text)
		}
		current = nil
	}
	blank := true
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "<!--") && strings.HasSuffix(trimmed, "-->") {
			continue
		}
		if strings.HasPrefix(trimmed, "#") || (blank && strings.HasPrefix(trimmed, "**")) {
			flush()
		}
		current = append(current, line)
		blank = trimmed == ""
	}
	flush()
	return out
}

func withoutFrontmatter(lines []string) []string {
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return lines
	}
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			return lines[i+1:]
		}
	}
	return lines
}

// cut is passage in pieces of at most limit bytes: whole lines where they
// fit, and a longer line at rune boundaries.
func cut(passage string, limit int) []string {
	if len(passage) <= limit {
		return []string{passage}
	}
	var pieces []string
	var current strings.Builder
	for _, line := range strings.Split(passage, "\n") {
		for len(line) > limit {
			if current.Len() > 0 {
				pieces = append(pieces, current.String())
				current.Reset()
			}
			end := limit
			for end > 0 && !runeStart(line[end]) {
				end--
			}
			pieces = append(pieces, line[:end])
			line = line[end:]
		}
		if current.Len() > 0 && current.Len()+1+len(line) > limit {
			pieces = append(pieces, current.String())
			current.Reset()
		}
		if current.Len() > 0 {
			current.WriteByte('\n')
		}
		current.WriteString(line)
	}
	if current.Len() > 0 {
		pieces = append(pieces, current.String())
	}
	return pieces
}

func runeStart(b byte) bool { return b&0xC0 != 0x80 }

// Turns is a meeting passage cut into what was said and who said it: body
// the passage without its turn labels, the `**speaker**` lines the note
// writes, optionally ` · start–end` after (meeting/adapter/note), and
// speakers each label's name once, in the order first heard. A bold run
// inside a line is somebody's words, so stays in body.
func Turns(passage string) (body string, speakers []string) {
	var kept []string
	for _, line := range strings.Split(passage, "\n") {
		if name, ok := turnLabel(line); ok {
			if !slices.Contains(speakers, name) {
				speakers = append(speakers, name)
			}
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n"), speakers
}

// turnLabel is the speaker a turn's label line names, and whether line is one.
func turnLabel(line string) (string, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(line), "**")
	if !ok {
		return "", false
	}
	name, span, ok := strings.Cut(rest, "**")
	if !ok || strings.TrimSpace(name) == "" || (span != "" && !strings.HasPrefix(span, " · ")) {
		return "", false
	}
	return strings.TrimSpace(name), true
}
