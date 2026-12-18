// Package savedtask is the saved-task library's one value, shared by every
// context that reads the library: agentrun, which owns it and alone writes it,
// workloop, whose pass is told it, and chat's surface, which lists it. It is
// the kernel's because workloop's domain may import nothing of agentrun's,
// and three copies of one task were three places a field could go missing.
package savedtask

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode"
)

// Task is a task written down but deliberately NOT queued: something to
// pick up later from a list, not work in flight. It is a distinct thing from
// agentrun's Task — a queued Task is a commitment the picker will act on, a
// saved one is a draft with an identity, and conflating them would make "saved" look
// like "will run". On disk it is schemas/saved-task.schema.json, mapped by
// internal/agentrun/adapter.
type Task struct {
	ID      string
	Title   string
	Prompt  string
	Created time.Time

	// Done and PullRequest are the task's done state: when it was marked done
	// and the pull request that finished it. Both are absent until then, and
	// they are a recorded fact rather than a reading — `cappy-worker backlog finish`
	// writes them, and nothing infers them from a merge, a run or a tracker.
	Done        time.Time
	PullRequest string

	// Origin is where the task was written down, recorded by the caller that
	// saved it. A task saved before origins were recorded carries none and
	// reads OriginUnknown: nothing infers one from the words or the time.
	Origin Origin

	// Shared is a task its submitter released to the team: it names no
	// owner, whoever its origin's member is. False on every task saved before
	// the field existed, so each of those stays its member's.
	Shared bool

	// Idle is a task its submitter asked to start only while demand is low:
	// it is never demand itself (Demands), and a wave holds its item as it
	// holds a refactor one. Review is a task whose pull requests a person
	// merges: the integrator leaves them open and names them. Both are
	// asserted when the task is saved, and inherited by the tasks a scoping
	// lane splits it into; nothing infers either from the words.
	Idle   bool
	Review bool
}

// Owner is whose task this is: its origin's member unless it is shared, and
// empty for a shared task or one with no member recorded.
func (t Task) Owner() string {
	if t.Shared {
		return ""
	}
	return t.Origin.Member()
}

// Origin is the surface a saved task was written down through.
//
// Two are deliberately absent, because nothing produces them: a schedule
// fires a task already saved and writes none, and the desk's hotkey dictates
// to the clipboard and never to the library. A path that saves from either
// brings its value back.
type Origin string

const (
	OriginUnknown    Origin = ""
	OriginTerminal   Origin = "terminal"   // cappy-worker backlog add or route
	OriginMicrophone Origin = "microphone" // the desk's task pad
	OriginBoard      Origin = "board"      // the tasks tab's n form
	OriginTelegram   Origin = "telegram"   // /add, /route or the composer's save
	OriginChatReply  Origin = "chat-reply" // a reply no session answers
	OriginAPI        Origin = "api"        // the worker's API, saving for its verified caller
	OriginLoop       Origin = "loop"       // the work loop's plan step, saving a red main's fix
	OriginSlack      Origin = "slack"      // an @cappy mention or a DM, saving for the roster's address
)

// By is o recording which member wrote the task down, as "telegram:42": a
// shared chat saves for whoever sent the words, and the surface alone cannot
// say who. A member is written after the first colon, so an origin recorded
// before members were, which has none, still reads as its surface.
func (o Origin) By(member string) Origin {
	if member == "" {
		return o
	}
	return o.Surface() + ":" + Origin(member)
}

// Surface is o without its member: what the task was written down through.
func (o Origin) Surface() Origin {
	surface, _, _ := strings.Cut(string(o), ":")
	return Origin(surface)
}

// Member is who wrote the task down, and empty where nobody was recorded.
func (o Origin) Member() string {
	_, member, _ := strings.Cut(string(o), ":")
	return member
}

// ErrNotAPullRequestURL refuses a done mark whose pull request is not an
// absolute http(s) URL: a task is marked done by the thing that finished it,
// and a word or a number names nothing somebody can open.
var ErrNotAPullRequestURL = errors.New("agentrun: a pull request is an absolute http(s) URL")

// ErrDoneByAnotherPullRequest refuses re-marking a done task with a different
// pull request. The first mark is the record; replacing it would make which
// pull request finished the task whichever somebody said last.
var ErrDoneByAnotherPullRequest = errors.New("agentrun: the task is already done by another pull request")

// IsDone says whether the task carries a done mark.
func (t Task) IsDone() bool { return t.PullRequest != "" }

// Demands is whether the task keeps demand from being low: one not done and
// not idle. An idle task counting would hold off the very state it waits for.
func (t Task) Demands() bool { return !t.IsDone() && !t.Idle }

// MarkDone records the task as done at now by pullRequest. It answers changed
// false for a task already done by the same pull request, which is a no-op
// and keeps the first time.
func (t Task) MarkDone(pullRequest string, now time.Time) (Task, bool, error) {
	u, err := url.Parse(pullRequest)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return t, false, fmt.Errorf("%w: %q", ErrNotAPullRequestURL, pullRequest)
	}
	switch {
	case t.PullRequest == pullRequest:
		return t, false, nil
	case t.IsDone():
		return t, false, fmt.Errorf("%w: %s", ErrDoneByAnotherPullRequest, t.PullRequest)
	}
	t.Done, t.PullRequest = now, pullRequest
	return t, true, nil
}

// IDMaxLen keeps an id short enough to travel inside a Telegram
// callback payload (64 bytes total, shared with a short action prefix) as
// well as being a comfortable filename.
const IDMaxLen = 40

// New derives a title and a stable, human-readable id from prompt.
// The prompt itself is stored verbatim — the title is a label, never a
// replacement for what was actually written.
func New(title, prompt string, origin Origin, now time.Time) (Task, error) {
	if strings.TrimSpace(prompt) == "" {
		return Task{}, fmt.Errorf("agentrun: a saved task needs a prompt")
	}
	if strings.TrimSpace(title) == "" {
		title = TitleFromPrompt(prompt)
	}
	id := SlugID(title)
	if id == "" {
		return Task{}, fmt.Errorf("agentrun: cannot derive an id from title %q", title)
	}
	return Task{ID: id, Title: title, Prompt: prompt, Created: now, Origin: origin}, nil
}

// TitleFromPrompt takes the prompt's first non-empty line as the label,
// trimmed to a length that reads as a list entry rather than a paragraph.
func TitleFromPrompt(prompt string) string {
	for _, line := range strings.Split(prompt, "\n") {
		line = strings.TrimSpace(strings.TrimLeft(line, "#-* \t"))
		if line == "" {
			continue
		}
		return truncateOnWord(line, 60)
	}
	return ""
}

// SlugID lowercases title and keeps only letters, digits, and single
// hyphens, so an id is safe as both a filename and a callback payload
// without any escaping anywhere downstream.
func SlugID(title string) string {
	var b strings.Builder
	lastHyphen := true // leading hyphens are suppressed
	for _, r := range strings.ToLower(title) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
			lastHyphen = false
		case !lastHyphen:
			b.WriteByte('-')
			lastHyphen = true
		}
		if b.Len() >= IDMaxLen {
			break
		}
	}
	return strings.Trim(b.String(), "-")
}

func truncateOnWord(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := s[:max]
	if i := strings.LastIndexByte(cut, ' '); i > max/2 {
		cut = cut[:i]
	}
	return strings.TrimSpace(cut) + "…"
}
