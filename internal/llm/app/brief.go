// Package app holds the llm context's use cases and the one port they run on.
//
// The context exists because cappy is about to want a model in three places —
// this brief, dictation routing, and the orchestration agent — and a script
// each would be three prompts, three clients and three places a key is
// resolved. What crosses the boundary is text: a caller hands over an
// instruction and a message and gets words back, and nothing above this package
// knows which provider answered or what it cost.
//
// There is no separate domain package. The invariants here are two length
// bounds and a non-empty answer, which is not enough behavior to be worth a
// layer of its own — the same judgement internal/transform/speak/app records
// for the same reason.
//
// internal/llm is the whole of what talks to a provider: this package holds the
// ports and use cases, and internal/llm/adapter/openrouter the one client.
// CAPPY_OPENROUTER_API_KEY is resolved at each composition root, and both
// binaries spend it: cappy-worker for every use case here, cappy-corpus only to clean
// an extraction. A caller that cannot get an answer sends what it already had,
// where it still has it. The format lives here and not at the binding.
package app

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Completer turns one instruction and one message into text. Implemented by
// internal/llm/adapter/openrouter.
//
// Two strings rather than a conversation, because every caller in sight asks
// one question and reads one answer: a port that carried a message list would
// be modelling a turn-taking nothing here does, and AGENTS.md's rule against
// modelling what nothing can produce applies to ports as much as to schemas. A
// conversation is a second port on the day something holds one.
type Completer interface {
	Complete(ctx context.Context, instruction, message string) (string, error)
}

// modelOf is the model a port — a Completer or a Decider — asks, where it can
// say: a pass whose answer is kept records it beside the answer. Optional
// rather than a port method, so a port that cannot say records none instead
// of a guess.
// decisionModelOf is the model a Decider decides with, where it names one
// apart from its chat model, else modelOf's.
func decisionModelOf(port any) string {
	if named, ok := port.(interface{ DecisionModel() string }); ok {
		return named.DecisionModel()
	}
	return modelOf(port)
}

func modelOf(port any) string {
	if named, ok := port.(interface{ Model() string }); ok {
		return named.Model()
	}
	return ""
}

// MaxMessageChars bounds what one rewrite will send. It is a cost guard rather
// than a provider limit: the input is whatever an agent wrote into NOTIFY, and
// an agent that wrote its whole session log there should be refused rather than
// paid for. A wave's honest notification is a few hundred characters.
const MaxMessageChars = 20000

// briefInstruction is the operator's format, written down once. It is prose
// because it is addressed to a model, and it is here rather than in cmd/ for
// the reason every capability rule is: a second surface asking for a brief must
// get the same format, not a second opinion about it.
const briefInstruction = `You rewrite one status message from a coding agent into the format its reader actually wants.

The reader is the operator who set the work going. They want to know what happened without asking. They do not want prose.

Rules:
- One line per task. Nothing else at all: no greeting, no heading, no totals, no sign-off, no summary of what the agents concluded, no description of the diffs.
- Each line is the task in a few plain words, then " - ", then exactly one state: done, half done, backend done, or blocked.
- Use the reader's words for a task, not the agent's. Shorter than the agent wrote it.
- Never name a task by a lane or item label such as "Lane Wo", Dz8, Ht-5 or Cw-M3: the reader does not know them. Say what the work is instead.
- Keep a pull request's link where the message gives one, after the task's words.
- A genuinely blocked line, and only a blocked line, may be followed by one or two sentences naming the decision that is waiting ("should this go here or there?"). Nothing else gets a sentence.
- Plain text. No markdown, no bullet characters, no code fences, no bold.
- If the message names no tasks, answer with the single line: nothing to report.`

// Briefer rewrites an agent's status message into the operator's brief.
type Briefer struct {
	completer Completer
}

// NewBriefer builds a Briefer over the port that answers it.
func NewBriefer(completer Completer) *Briefer {
	return &Briefer{completer: completer}
}

// Brief rewrites message into the operator's format.
//
// What it deliberately does not do is check that the answer is in that format.
// A line missing its state is still a status the operator can read, and
// refusing it would turn a model having a bad day into no notification at all —
// which is the failure the whole capability exists to end. The format is
// argued for in the instruction and nowhere enforced.
func (b *Briefer) Brief(ctx context.Context, message string) (string, error) {
	message = strings.TrimSpace(message)
	if message == "" {
		return "", fmt.Errorf("brief: the message to rewrite is empty")
	}
	if n := utf8.RuneCountInString(message); n > MaxMessageChars {
		return "", fmt.Errorf("brief: the message is %d characters, which exceeds the %d character limit", n, MaxMessageChars)
	}

	answer, err := b.completer.Complete(ctx, briefInstruction, message)
	if err != nil {
		return "", err
	}

	answer = tidy(answer)
	if answer == "" {
		return "", fmt.Errorf("brief: the model returned nothing to send")
	}
	return answer, nil
}

// tidy removes the two decorations a model adds whatever the instruction says:
// a fenced block around the whole answer, and blank lines between the lines. It
// is not format enforcement — it deletes nothing a reader would have wanted.
func tidy(answer string) string {
	lines := strings.Split(strings.TrimSpace(answer), "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimRight(line, " \t")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "```") {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}
