package main

import (
	"context"
	"io"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

// cliLines is cappy-corpus's components for the lines a command writes to w —
// theme.CLI under this binary's name, so its result, note and caution lines
// grow from its own seed. w is the raw stream: a theme writer is never a
// terminal, and would cost the marks.
func cliLines(ctx context.Context, w io.Writer) theme.Components {
	return theme.CLI(ctx, "cappy-corpus", w)
}
