package app

import (
	"cmp"
	"strings"
)

// server is the preprint or index server a paper's record names, empty for
// anything else.
func server(e Entry) string {
	if e.Source != "literature" || e.Citation == nil {
		return ""
	}
	return e.Citation.Server
}

// Channel is the Slack channel a message is held under, as its locator
// carries it, empty for anything else: an id, as no record names it more.
func (e Entry) Channel() string {
	rest, ok := strings.CutPrefix(e.Locator, "slack/channels/")
	if !ok || e.Source != "slack" {
		return ""
	}
	id, _, _ := strings.Cut(rest, "/")
	return id
}

// ChannelLabel is a Slack message's channel as "#name" where its note names
// it, else an unnamed channel: an unknown channel is never guessed, and its
// id never drawn.
func (e Entry) ChannelLabel() string {
	if e.ChannelName == "" && e.Channel() == "" {
		return ""
	}
	return slackName(cmp.Or(e.ChannelName, e.Channel()))
}
