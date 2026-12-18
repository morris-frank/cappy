package app

import (
	"context"
	"strings"
)

// Research is the capture bar's Research mode: a question typed in place and
// started on the active worker as its workspace-research row, an agent
// researching it in the knowledge repository. **The one capture that starts
// an agent**, by the operator's library task add-research-menu-to-cappy-applet
// (2026-11-13): submitting it is its confirmation, as an answer's is a
// question's. It only starts the run; nothing here steers one already
// running. Start says how it went, a notification either way. The zero value
// draws none.
type Research struct {
	Start func(ctx context.Context, question string)
}

func (r Research) modes(a Actions) []CaptureMode {
	if r.Start == nil {
		return nil
	}
	return []CaptureMode{{
		ID: "research", Label: "Research", Placeholder: "A question for an agent to research…",
		Action: a.add("capture.research", func(ctx context.Context, words string) {
			if words = strings.TrimSpace(words); words != "" {
				r.Start(ctx, words)
			}
		}),
	}}
}
