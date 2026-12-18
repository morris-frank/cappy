// Package banner renders the header a cappy binary prints above a command: its
// own pixel wordmark, its own name, and the command path beside them.
//
// It used to render one wordmark for every binary, on the argument that a
// second mark would mean two composition roots disagreeing about what a cappy
// invocation looks like. That argument died with the premise: the estate is
// parallel tools rather than one toolbox wearing one name, and a colleague
// running `cappy-corpus` is not running cappy — they are running cappy-corpus. So
// the mark and the title are the caller's, and this package holds the drawing
// rather than the identity. See Mark.
package banner

import "fmt"

// Line returns the header text: the binary's own title, and the command path
// beside it. An empty tool is the bare invocation, which is the binary
// announcing itself and nothing else.
func Line(title, tool string) string {
	if tool == "" {
		return title
	}
	return fmt.Sprintf("%s · %s", title, tool)
}
