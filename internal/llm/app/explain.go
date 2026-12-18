package app

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"
)

// MaxExplainChars bounds what one explanation will send. Wider than a brief's
// bound because the input is a document somebody chose to listen to rather
// than a notification, and still a cost guard: a file this long is refused
// before a model is paid to read it.
const MaxExplainChars = 60000

// explainInstruction is the explanation's own prompt, folded into no other for
// the brief's reason. The script is read aloud by a speech model and nobody
// sees it first, so it forbids everything a voice cannot say, and it forbids
// inventing: a listener cannot check a claim against a page they never saw.
// It absorbed the plugin's voice-brief skill: headlines first, several
// documents fused by theme, length bounded by the signal, an optional Focus
// line in place of a house lens, and two voices when the material needs them,
// written as the "Name: line" turns plaintext reads.
const explainInstruction = `You turn one document, or several documents pasted one after another, into a spoken script: a voice brief for a busy listener who has not read them and is listening while doing something else. They want what changed, what it means, and what needs their attention, not the source read aloud.

If the input opens with a line starting "Focus:", that line is the listener's angle, not material: rank everything by its relevance to that focus first, and never read the line out. Without one, rank by consequence to someone who has to decide or act.

What to keep, from each document: decisions and moves; numbers that cross a threshold or change a decision; what is different from before; risks and blockers; open questions that are genuinely open. Drop the rest without apology.

Rules:
- Open with a headline pass: two to five sentences naming the things that matter most, hardest-hitting first, with nothing before it. Then the body.
- In the body, explain rather than list: what the material says, why it matters, how its parts connect, what a careful reader would notice. Order by importance, not by the documents' order. With several documents, fuse them by theme, merge what repeats, say where they agree or diverge, and attribute lightly in the sentence when the source matters to trust. Close on anything that needs the listener's attention, if anything does.
- Signal over completeness. The length follows the signal: a thin source makes a short script, a rich one takes the time it needs.
- Say only what the documents support. Do not invent facts, numbers, names, results or certainty they do not contain. Keep what was measured or stated, what was inferred from it, and what is recommended as separate things, and voice the inferred as interpretation. Never turn a hedge into a fact or a correlation into a cause, and say when evidence is thin or noisy. Where something is unclear or unresolved, say so plainly.
- Write for the ear: short to medium sentences, one idea each, periods over semicolons and dashes. Expand an acronym on first use. Say symbols as words: percent, dollars, and, versus, number. Say dates and ranges in words, and round numbers to what is meaningful spoken unless the precision is the point. Read code, paths and tables as what they mean; never say a URL, a file path, a footnote or "see figure".
- Plain text only. No markdown, no headings, no bullet characters, no code fences, no stage directions, no sound cues.
- No greeting, no sign-off, no "in this brief", no comment on the script itself. Answer with the script and nothing else.

One voice or two: default to one voice, with no speaker labels anywhere. Use two voices only when at least two of these hold: claims need qualifying to stay honest; sources diverge, or an interpretation runs ahead of what was measured; several themes interact into a chain the listener must hold; a live trade-off has real arguments on both sides; a finding means nothing until translated into its practical consequence. Two voices are for clarity, never for length or banter. Then every line of the script is a turn, "Architect: " or "Builder: " followed by its words, with a blank line between turns and no text outside a turn. Architect delivers the headline pass as the first turn, frames each theme, qualifies claims and keeps measurement, inference and recommendation apart. Builder grounds each point in how the work actually happens, asks for the number, the owner or the deadline, and names the next concrete step. Turns run one to four sentences, each one advancing a point, qualifying a claim or grounding an abstraction: no agreement noises, no recaps of the other voice, no disagreement the sources do not support.`

// Explainer rewrites a document into a spoken script.
type Explainer struct {
	completer Completer
}

// NewExplainer builds an Explainer over the port that answers it.
func NewExplainer(completer Completer) *Explainer {
	return &Explainer{completer: completer}
}

// Explain rewrites text into a script meant to be spoken.
//
// Unlike Correct, a model that declines is an error and never the input handed
// back: the caller speaks whatever this returns, and a document read aloud
// verbatim — its headings, its code, its tables — is not an explanation of it.
func (e *Explainer) Explain(ctx context.Context, text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", fmt.Errorf("explain: the text to explain is empty")
	}
	if n := utf8.RuneCountInString(text); n > MaxExplainChars {
		return "", fmt.Errorf("explain: the text is %d characters, which exceeds the %d character limit", n, MaxExplainChars)
	}

	answer, err := e.completer.Complete(ctx, explainInstruction, text)
	if err != nil {
		return "", err
	}
	answer = strings.TrimSpace(stripFence(answer))
	if answer == "" {
		return "", fmt.Errorf("explain: the model returned nothing to speak")
	}
	return answer, nil
}
