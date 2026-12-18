package domain

import (
	"path"
	"strconv"
	"strings"
)

// The vault's frontmatter contract (team/index.md) asks every note for an
// `author:`, its owner: whoever wrote it or took it on. Nobody fills it in by
// hand, so the desk does, once, when a note first reaches the team: the
// person whose desk saved it is, for a note new to the vault, its owner, and
// for a note an agent drafted, the person it drafted for. Only a note that
// is new is stamped, never one already in the vault, because an edit does
// not make its editor the owner; and only with a name the sign-in gave,
// never a guess from the address.

// unstamped are the types whose author is somebody outside the team (a
// clipped page, a paper, a correspondent) or nobody (a verbatim record).
var unstamped = map[string]bool{"bookmark": true, "reference": true, "transcript": true, "email": true}

// leading are the keys team/index.md orders before author.
var leading = map[string]bool{"type": true, "title": true, "description": true, "resource": true, "tags": true}

// Stampable is whether a new file at p, slash-separated and relative to the
// checkout, is a note StampAuthor may stamp: Markdown, not a template, whose
// empty author is the point, and not one of the files the contract exempts.
func Stampable(p string) bool {
	base := path.Base(p)
	switch {
	case path.Ext(p) != ".md", strings.HasSuffix(base, ".excalidraw.md"):
		return false
	case base == "README.md", base == "AGENTS.md", base == "CLAUDE.md":
		return false
	}
	top, _, _ := strings.Cut(p, "/")
	return top != "templates" && top != RootDir && !strings.HasPrefix(top, ".")
}

// StampAuthor is note with `author: name` in its frontmatter, and true, when
// it has a frontmatter block at byte 0 naming no author and a type that is
// ours. Anything else, an unclosed or CRLF block included, comes back as it
// was, with false. The line goes where team/index.md orders it: in place of
// an empty author, else before the first key that follows tags.
func StampAuthor(note []byte, name string) ([]byte, bool) {
	name = strings.TrimSpace(name)
	text := string(note)
	if name == "" || !strings.HasPrefix(text, "---\n") {
		return note, false
	}
	lines := strings.Split(text, "\n")
	end := -1
	for i := 1; i < len(lines); i++ {
		if lines[i] == "---" {
			end = i
			break
		}
	}
	if end < 0 {
		return note, false
	}
	stamp := "author: " + yamlScalar(name)
	at, empty := end, -1
	for i := 1; i < end; i++ {
		key, value, ok := topLevel(lines[i])
		if !ok {
			continue
		}
		switch {
		case key == "type" && unstamped[unquote(value)]:
			return note, false
		case key == "author":
			listed := i+1 < end && strings.HasPrefix(strings.TrimSpace(lines[i+1]), "-")
			if unquote(value) != "" || listed {
				return note, false
			}
			empty = i
		case !leading[key] && at == end:
			at = i
		}
	}
	if empty >= 0 {
		lines[empty] = stamp
	} else {
		lines = append(lines[:at], append([]string{stamp}, lines[at:]...)...)
	}
	return []byte(strings.Join(lines, "\n")), true
}

// topLevel is the key and value of a line that opens a top-level key.
func topLevel(line string) (key, value string, ok bool) {
	if line == "" || line[0] == ' ' || line[0] == '\t' || line[0] == '-' || line[0] == '#' {
		return "", "", false
	}
	key, value, ok = strings.Cut(line, ":")
	if !ok || strings.ContainsAny(key, " \t\"'") {
		return "", "", false
	}
	return key, strings.TrimSpace(value), true
}

func unquote(v string) string {
	if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
		return strings.TrimSpace(v[1 : len(v)-1])
	}
	return v
}

// yamlScalar is name as a YAML scalar: plain where YAML reads it back as
// written, double-quoted where it would not.
func yamlScalar(name string) string {
	if strings.ContainsAny(name, ":#\"'[]{},&*!|>%@`") {
		return strconv.Quote(name)
	}
	return name
}
