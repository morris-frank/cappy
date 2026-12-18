package app

import "context"

// TextCompleter is the port project inference's advisory selector
// (adapter.LLMSelector) asks for one LLM answer. The selector does not know
// which agent serves it, how that agent is invoked, or whether a subprocess is
// involved at all, so "add a third agent" is a change it never sees.
//
// schema, when non-empty, requests structured output; the returned bytes are
// the agent's answer verbatim, parsed by the caller.
type TextCompleter interface {
	Complete(ctx context.Context, prompt, schema string) ([]byte, error)
}
