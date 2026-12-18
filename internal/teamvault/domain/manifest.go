package domain

import (
	"fmt"
	"path"
	"slices"
	"strings"
)

// RootDir is where the team checkout carries the files it installs into the
// vault root around it, and ManifestName the file there listing them.
const (
	RootDir      = "_root"
	ManifestName = "MANIFEST"
	// RecordName is the vault root's record of what the desk installed
	// there, itself in the manifest's format.
	RecordName = ".cappy-root-files"
)

// Manifest is the files the team vault installs into the vault root, one
// slash-separated path per line relative to both _root/ and the root, blank
// lines and #-comments ignored: a curated .obsidian subset, .claude skills,
// an AGENTS.md for agents opened at the root.
//
// The desk owns exactly the files listed and nothing else. A listed file is
// the team's: whatever is at its path in the root, a local edit included, is
// overwritten by the team's copy on the next pull. Every unlisted file is left
// alone, and a file dropped from the manifest is removed from the root only
// if the desk installed it.
//
// A manifest naming the checkout itself, a path outside the root, or an
// Obsidian workspace file, which is one person's layout, is refused whole.
type Manifest struct {
	Paths []string
}

// ParseManifest reads a manifest, its paths sorted and unique.
func ParseManifest(data []byte) (Manifest, error) {
	var m Manifest
	for line := range strings.Lines(string(data)) {
		p := strings.TrimSpace(line)
		if p == "" || strings.HasPrefix(p, "#") {
			continue
		}
		if err := sharable(p); err != nil {
			return Manifest{}, err
		}
		m.Paths = append(m.Paths, p)
	}
	slices.Sort(m.Paths)
	m.Paths = slices.Compact(m.Paths)
	return m, nil
}

func sharable(p string) error {
	top, _, _ := strings.Cut(p, "/")
	base := path.Base(p)
	switch {
	case path.IsAbs(p) || p == ".." || strings.HasPrefix(p, "../") || path.Clean(p) != p || strings.Contains(p, `\`):
		return fmt.Errorf("manifest: %q is not a clean path inside the vault root", p)
	case top == "team":
		return fmt.Errorf("manifest: %q is inside the team checkout", p)
	case p == RecordName || p == ManifestName:
		return fmt.Errorf("manifest: %q is the desk's own bookkeeping", p)
	case top == ".obsidian" && strings.HasPrefix(base, "workspace") && path.Ext(base) == ".json":
		return fmt.Errorf("manifest: %q is one person's Obsidian layout", p)
	}
	return nil
}

// Dropped is what installed holds and m no longer lists.
func (m Manifest) Dropped(installed Manifest) []string {
	var gone []string
	for _, p := range installed.Paths {
		if !slices.Contains(m.Paths, p) {
			gone = append(gone, p)
		}
	}
	return gone
}
