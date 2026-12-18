package app

import (
	"regexp"
	"strconv"
	"strings"
)

// Question is what an agent asked the operator at the end of a session,
// read from a marked block in its own output. A surface draws it as a
// question — chat as one button per option — and the answer is the session's
// next turn.
//
// The marker is plain text on purpose: it is the one channel every binding
// already has, and an agent that did not follow it asked nothing, which
// leaves the report exactly as it was.
//
//	QUESTION: Which store should the sessions live in?
//	1. SQLite
//	2. the bucket
//	END QUESTION
type Question struct {
	// Text is the question, every line of it that is not an option.
	Text string
	// Options are the numbered lines in order, without their numbers. None
	// is a question answered in words.
	Options []string
	// Access is the ACCESS line's command or step: the agent is blocked on a
	// login or access only the operator can grant, and the question is
	// domain.QuestionAccess. With no options of its own it is answered Done.
	Access string
}

const (
	questionOpen   = "QUESTION:"
	questionClose  = "END QUESTION"
	questionAccess = "ACCESS:"
	// accessDone is an access question's one answer where the agent offered
	// none: the operator has done it, and the agent retries.
	accessDone = "Done"
)

// AskInstruction is what a launch that MayAsk is told, appended to its
// prompt, so the marker ParseQuestion reads is the one the agent was given.
const AskInstruction = "If you need a decision from the operator before you can go on, end your final " +
	"output with exactly one block in this form, and then stop:\n\n" +
	questionOpen + " <the question>\n1. <first option>\n2. <second option>\n" + questionClose + "\n\n" +
	"Options are optional; leave them out for a question answered in words. " +
	"If what stops you is a login or access only the operator can grant, put one line " +
	questionAccess + " <the exact command or step the operator runs> after the question, and no options; " +
	"the answer " + accessDone + " means they have, so retry from where you stopped. " +
	"The answer arrives as your next turn. Ask nothing if you can proceed."

var optionLine = regexp.MustCompile(`^\s*(\d+)[.)]\s+(.+?)\s*$`)

// ParseQuestion reads the last closed QUESTION block in output. The last,
// because a question is how a session ended and the output before it may
// quote an earlier one; closed, because a block with no end is an agent cut
// off mid-question, and buttons for half a list would be a guess.
func ParseQuestion(output string) (Question, bool) {
	lines := strings.Split(output, "\n")
	end := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) == questionClose {
			end = i
			break
		}
	}
	start := -1
	for i := end - 1; i >= 0; i-- {
		if strings.HasPrefix(strings.TrimSpace(lines[i]), questionOpen) {
			start = i
			break
		}
	}
	if end < 0 || start < 0 {
		return Question{}, false
	}
	var q Question
	text := []string{strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(lines[start]), questionOpen))}
	for _, line := range lines[start+1 : end] {
		if step, ok := strings.CutPrefix(strings.TrimSpace(line), questionAccess); ok {
			q.Access = strings.TrimSpace(step)
			continue
		}
		if m := optionLine.FindStringSubmatch(line); m != nil {
			q.Options = append(q.Options, m[2])
			continue
		}
		text = append(text, strings.TrimSpace(line))
	}
	q.Text = strings.TrimSpace(strings.Join(text, "\n"))
	if q.Text == "" {
		return Question{}, false
	}
	if q.Access != "" && len(q.Options) == 0 {
		q.Options = []string{accessDone}
	}
	return q, true
}

// Asked is whether there is a question at all.
func (q Question) Asked() bool { return q.Text != "" }

// String is the block ParseQuestion reads, so a surface can keep a question
// as the text it arrived in.
func (q Question) String() string {
	if !q.Asked() {
		return ""
	}
	var b strings.Builder
	b.WriteString(questionOpen + " " + q.Text + "\n")
	if q.Access != "" {
		b.WriteString(questionAccess + " " + q.Access + "\n")
	}
	for i, option := range q.Options {
		b.WriteString(strconv.Itoa(i+1) + ". " + option + "\n")
	}
	b.WriteString(questionClose)
	return b.String()
}

// FreshPrompt is the turn a fresh session is handed when the one that asked
// could not be resumed: the question quoted and the answer given, since the
// new agent never saw either.
func (q Question) FreshPrompt(answer string) string {
	return "An earlier agent session in this directory asked the operator a question and could not be " +
		"resumed, so you are picking its work up fresh. Its question was:\n\n" + q.String() +
		"\n\nThe operator answered:\n\n" + answer + "\n\nCarry on from that answer."
}
