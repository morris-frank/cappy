package app

import "fmt"

// Trigger is an input event on the desk that reaches a catalogued operation:
// a file dropped on the menu bar. It is the one port every one of
// them goes through, so the rule below is checked here and nowhere per path.
//
// **No trigger reaches an operation that starts an agent.** A chord or a
// single press is nobody confirming anything. The one desk input that could —
// the Launchpad's task pad with shift latched — left cappy with the
// Launchpad (morris-frank/launchpad-status-grid), and a trigger added here that
// should start one is a decision about what confirms it, made first.
type Trigger int

const (
	// The zero Trigger is nobody's, and reaches nothing.
	_ Trigger = iota
	// ExplainDrop is a file dropped on the menu bar, narrated beside itself.
	ExplainDrop
)

// reaches is each trigger's operation, by its catalogue name.
var reaches = map[Trigger]string{
	ExplainDrop: "speech-narrate",
}

// startsAgent is every catalogue operation whose result is an agent running.
// A row added to the catalogue that starts one belongs here too.
var startsAgent = map[string]bool{
	"recording-start":     true,
	"recording-decide":    true,
	"backlog-start":       true,
	"session-continue":    true,
	"question-answer":     true,
	"workspace-review":    true,
	"workspace-summarize": true,
	"loop-step":           true,
	"loop-start-batch":    true,
	"session-start":       true,
}

// Operation is the catalogue operation t reaches, refused by Reach.
func (t Trigger) Operation() (string, error) {
	op, ok := reaches[t]
	if !ok {
		return "", fmt.Errorf("desk: trigger %d reaches no operation", int(t))
	}
	return op, Reach(t, op)
}

// Reach refuses operation from t when it starts an agent.
func Reach(t Trigger, operation string) error {
	if startsAgent[operation] {
		return fmt.Errorf("desk: %s starts an agent, and no desk trigger may", operation)
	}
	return nil
}
