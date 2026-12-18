package app

import (
	"context"
	"net/http"
	"net/url"
	"strings"
)

// Proposals answers the issues a shown meeting's recorder proposed from it
// (meeting/app's ProposeIssues), read off held, the captures the page found
// it was assembled from. It reads the reader from the context, as Corpus
// does, and answers none to a reader the meeting's attendee rule does not
// grant: whether a page was drawn is not whether its proposals may be.
//
// It files nothing and holds no tracker. A proposal's one action is a link
// to Linear's own new-issue form, prefilled, that the reader submits there
// as themselves; cappy makes no call to Linear from this page. Filing through
// cappy-worker's Linear adapter instead, so a second filing of one task is
// stopped, was not taken here: it would have cappy-worker read proposals across
// a context boundary, and is a person's call.
type Proposals interface {
	Proposed(ctx context.Context, meeting Document, held []HeldCapture) ([]ProposedIssue, error)
}

// ProposedIssue is one proposal as the page draws it: the recorder's words,
// whom it named as assignee, empty where nobody, as it named them, and the
// meeting's label and the intake ID of the bytes it was read from.
type ProposedIssue struct {
	Title, Assignee, MeetingLabel, IntakeID string
}

// WithProposals draws a shown meeting's proposed issues, each linked to
// Linear's new-issue form for team, its key as config.toml's [serve]
// linear_team says; an empty team draws them with no link, and says why.
func (p *Page) WithProposals(proposals Proposals, team string) *Page {
	p.proposals, p.linearTeam = proposals, strings.TrimSpace(team)
	return p
}

// proposalsView is a shown meeting's proposals as the page draws them.
// Unread is a read that failed, never drawn as none proposed; NoTeam is a
// page configured with no Linear team, whose proposals carry no link.
type proposalsView struct {
	Items  []proposalView
	Unread bool
	NoTeam bool
}

type proposalView struct {
	Title string
	// Assignee is whom the recorder named, or nil where it named nobody.
	Assignee *assigneeView
	// File is Linear's new-issue form prefilled with this proposal, or ""
	// where no team is configured.
	File string
}

// assigneeView is a proposal's assignee: Said as the recorder named them,
// Name the person's name in it, which its tag shows and is coloured by.
type assigneeView struct{ Name, Said string }

// assigneeName is said's name ahead of an address in angle brackets, "Ada
// Example" of "Ada Example <ada@example.com>", or said whole.
func assigneeName(said string) string {
	if name, _, ok := strings.Cut(said, " <"); ok && strings.TrimSpace(name) != "" {
		return strings.TrimSpace(name)
	}
	return said
}

// meetingProposals draws the proposals for view's meeting, to a known reader
// only; a failure to read them is said and logged, the page left whole.
func (p *Page) meetingProposals(r *http.Request, view *pageView) {
	if _, known := ReaderFrom(r.Context()); !known {
		return
	}
	doc := *view.Document
	issues, err := p.proposals.Proposed(r.Context(), doc, view.Kept)
	if err != nil {
		p.logger.ErrorContext(r.Context(), "corpus page: the proposed issues could not be read", "err", err)
		view.Proposals = &proposalsView{Unread: true}
		return
	}
	if len(issues) == 0 {
		return
	}
	shown := &proposalsView{NoTeam: p.linearTeam == ""}
	page := pageURL(r, doc.Locator)
	for _, issue := range issues {
		item := proposalView{Title: issue.Title}
		if issue.Assignee != "" {
			item.Assignee = &assigneeView{Name: assigneeName(issue.Assignee), Said: issue.Assignee}
		}
		if p.linearTeam != "" {
			item.File = linearNewIssue(p.linearTeam, issue, page)
		}
		shown.Items = append(shown.Items, item)
	}
	view.Proposals = shown
}

// linearNewIssue is Linear's new-issue form for team, prefilled with issue's
// words as its title and, as its description, where it came from: the
// meeting's label and page, and the intake ID of the held bytes it was read
// from. The reader submits it in Linear, or does not.
func linearNewIssue(team string, issue ProposedIssue, page string) string {
	var description strings.Builder
	description.WriteString("Proposed by Jamie from this meeting, unverified; filed by a person from cappy's page.\n\n")
	if issue.Assignee != "" {
		description.WriteString("Assignee as Jamie named them: " + issue.Assignee + "\n")
	}
	description.WriteString("Meeting: " + issue.MeetingLabel + "\n")
	description.WriteString("Page: " + page + "\n")
	description.WriteString("Intake ID: " + issue.IntakeID + "\n")
	query := url.Values{"title": {issue.Title}, "description": {description.String()}}
	return "https://linear.app/team/" + url.PathEscape(team) + "/new?" + query.Encode()
}

// pageURL is the shown meeting's page as the reader reached it: the host
// they asked, over the scheme a proxy in front says it was asked over, and
// otherwise over the listener's own.
func pageURL(r *http.Request, locator string) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if forwarded := r.Header.Get("X-Forwarded-Proto"); forwarded == "https" || forwarded == "http" {
		scheme = forwarded
	}
	return (&url.URL{Scheme: scheme, Host: r.Host, Path: "/show", RawQuery: url.Values{"locator": {locator}}.Encode()}).String()
}
