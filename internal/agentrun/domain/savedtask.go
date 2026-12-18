package domain

import (
	"time"

	"github.com/morris-frank/cappy/internal/platform/kernel/savedtask"
)

// SavedTask is the kernel's saved task, named here for agentrun, which owns
// the library and alone writes it. An alias and never a copy: workloop's pass
// and chat's picker read this very type through the kernel.
type (
	SavedTask  = savedtask.Task
	TaskOrigin = savedtask.Origin
)

const (
	OriginUnknown     = savedtask.OriginUnknown
	OriginTerminal    = savedtask.OriginTerminal
	OriginMicrophone  = savedtask.OriginMicrophone
	OriginBoard       = savedtask.OriginBoard
	OriginTelegram    = savedtask.OriginTelegram
	OriginChatReply   = savedtask.OriginChatReply
	OriginAPI         = savedtask.OriginAPI
	OriginLoop        = savedtask.OriginLoop
	OriginSlack       = savedtask.OriginSlack
	SavedTaskIDMaxLen = savedtask.IDMaxLen
)

var (
	ErrNotAPullRequestURL       = savedtask.ErrNotAPullRequestURL
	ErrDoneByAnotherPullRequest = savedtask.ErrDoneByAnotherPullRequest
)

// NewSavedTask is savedtask.New.
func NewSavedTask(title, prompt string, origin TaskOrigin, now time.Time) (SavedTask, error) {
	return savedtask.New(title, prompt, origin, now)
}

// TitleFromPrompt is savedtask.TitleFromPrompt.
func TitleFromPrompt(prompt string) string { return savedtask.TitleFromPrompt(prompt) }
