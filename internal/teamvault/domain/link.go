// Package domain holds the team vault's rules over its own notes.
package domain

import (
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
)

// Tree is the team checkout's files, as Obsidian resolves a link against
// them: by path from the tree's root, from the linking note's folder, from
// the vault root the tree is mounted under, or by its shortest unique
// suffix — a bare basename when nothing else shares it. Matching is
// case-insensitive, as Obsidian's is.
//
// Only the team tree is consulted, never the vault root around it: a link
// that resolves only into meetings/ or a private store is a dead link for
// every other reader and leaks the name it points at, and a link that
// resolves nowhere is dead for everyone. Ambiguity is no refusal; Obsidian
// picks one, and either is in the tree.
type Tree struct {
	mount  string
	files  map[string]bool
	byName map[string][]string
}

// NewTree is the tree mounted at mount under the vault root ("team"),
// holding paths, slash-separated and relative to its own root.
func NewTree(mount string, paths []string) Tree {
	t := Tree{mount: strings.ToLower(mount), files: map[string]bool{}, byName: map[string][]string{}}
	for _, p := range paths {
		p = strings.ToLower(path.Clean(p))
		t.files[p] = true
		t.byName[path.Base(p)] = append(t.byName[path.Base(p)], p)
	}
	return t
}

// Refusal is one link in one note that resolves nowhere in the team tree.
type Refusal struct {
	Note string
	Link string
}

func (r Refusal) String() string { return r.Note + ": " + r.Link }

var (
	wikilink = regexp.MustCompile(`!?\[\[([^\[\]\n]+?)\]\]`)
	mdlink   = regexp.MustCompile(`!?\[[^\]\n]*\]\(([^)\n]*)\)`)
	scheme   = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*:`)
	fence    = regexp.MustCompile("(?m)^[ \t]*(```|~~~)")
	span     = regexp.MustCompile("`[^`\n]*`")
)

// Refuse is every [[wikilink]], ![[embed]] and markdown link in the note at
// note (a path in the tree) whose target the tree does not hold, in the
// order they appear. A link inside code is text, and an external URL or a
// heading in the same note is no file.
func (t Tree) Refuse(note string, body []byte) []Refusal {
	text := blankCode(string(body))
	type found struct {
		at     int
		link   string
		target string
	}
	var links []found
	for _, m := range wikilink.FindAllStringSubmatchIndex(text, -1) {
		target, _, _ := strings.Cut(text[m[2]:m[3]], "|")
		links = append(links, found{m[0], text[m[0]:m[1]], strings.TrimSuffix(target, `\`)})
	}
	for _, m := range mdlink.FindAllStringSubmatchIndex(text, -1) {
		dest := strings.TrimSpace(text[m[2]:m[3]])
		if strings.HasPrefix(dest, "<") {
			dest, _, _ = strings.Cut(dest[1:], ">")
		} else {
			dest, _, _ = strings.Cut(dest, " ")
		}
		if scheme.MatchString(dest) {
			continue
		}
		if decoded, err := url.PathUnescape(dest); err == nil {
			dest = decoded
		}
		links = append(links, found{m[0], text[m[0]:m[1]], dest})
	}
	sort.Slice(links, func(i, j int) bool { return links[i].at < links[j].at })

	var refused []Refusal
	for _, l := range links {
		if !t.resolves(note, l.target) {
			refused = append(refused, Refusal{Note: note, Link: l.link})
		}
	}
	return refused
}

// resolves says whether target, as written in note, names a file in the
// tree; an empty target, after its heading or block is cut, is the note.
func (t Tree) resolves(note, target string) bool {
	target, _, _ = strings.Cut(strings.ToLower(strings.TrimSpace(target)), "#")
	target = strings.TrimPrefix(target, "/")
	if target == "" {
		return true
	}
	dir := path.Dir(strings.ToLower(note))
	for _, c := range []string{target, target + ".md"} {
		if t.files[path.Join(dir, c)] || t.files[path.Clean(c)] {
			return true
		}
		if rest, ok := strings.CutPrefix(c, t.mount+"/"); ok && t.files[path.Clean(rest)] {
			return true
		}
		for _, p := range t.byName[path.Base(c)] {
			if p == c || strings.HasSuffix(p, "/"+c) {
				return true
			}
		}
	}
	return false
}

// blankCode replaces fenced blocks and inline code spans with spaces, keeping
// every offset, so a link written as an example is not read as one.
func blankCode(s string) string {
	b := []byte(s)
	blank := func(from, to int) {
		for i := from; i < to; i++ {
			if b[i] != '\n' {
				b[i] = ' '
			}
		}
	}
	fences := fence.FindAllStringIndex(s, -1)
	for i := 0; i+1 < len(fences); i += 2 {
		blank(fences[i][0], fences[i+1][1])
	}
	if len(fences)%2 == 1 {
		blank(fences[len(fences)-1][0], len(b))
	}
	for _, m := range span.FindAllStringIndex(string(b), -1) {
		blank(m[0], m[1])
	}
	return string(b)
}
