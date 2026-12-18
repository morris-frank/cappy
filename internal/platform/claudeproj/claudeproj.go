// Package claudeproj holds one rule: how Claude Code names the directory it
// keeps a working directory's transcripts in.
//
// It sits in platform because two contexts need it and neither may own it for
// the other — the workspace board reads those directories to say which agent
// is writing where, and the agent context reads them to find the transcript a
// recorded launch left behind. It is the same arrangement, and the same
// reason, as internal/platform/fence: a rule two contexts share and neither
// owns. A second copy of ten lines of another program's naming rule is two
// copies that drift, and the drift is silent — a board that attributes nothing
// looks exactly like a machine nobody has launched an agent on.
//
// The rule is an observation of a program cappy does not control and not a
// documented interface, so a layout that stops matching must yield nothing
// rather than a wrong attribution.
package claudeproj

import "strings"

// Dir is the directory name Claude Code gives the working directory path.
// Every character outside [A-Za-z0-9-] becomes a dash.
//
// The mapping loses information — a dash may have been a slash, a dot or an
// underscore — so it cannot be reversed, which is why everything here encodes
// forwards and compares.
func Dir(path string) string {
	var b strings.Builder
	b.Grow(len(path))
	for _, r := range path {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	return b.String()
}

// UnderEncoded reports whether dirName is the directory of the root encodedRoot
// encodes, or one beneath it; encodedRoot is Dir(root).
//
// The encoding is prefix-preserving: the encoding of a subdirectory is the
// encoding of its parent followed by a dash, so a forward comparison is exact
// in the direction that matters. The trailing dash is what keeps "/code/mario"
// from claiming "/code/mariox".
//
// What it cannot do is separate a separator from a dash that was already
// there: "/code/mario-plugin" and "/code/mario/plugin" encode identically, so
// a sibling repository whose name extends another's reads as being under it.
// That is the information the encoding lost and no comparison here can get
// back. A caller with several candidate roots resolves it by preferring the
// longest — which is what makes a worktree beat the checkout it was cut from —
// and a caller with one narrows by something other than the path.
func UnderEncoded(dirName, encodedRoot string) bool {
	return dirName == encodedRoot || strings.HasPrefix(dirName, encodedRoot+"-")
}
