package app

import (
	"context"
	"errors"
	"html"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// heldProposals proposes issues on every meeting it is asked about, and
// counts the asks.
type heldProposals struct {
	issues []ProposedIssue
	err    error
	asked  int
}

func (h *heldProposals) Proposed(context.Context, Document, []HeldCapture) ([]ProposedIssue, error) {
	h.asked++
	return h.issues, h.err
}

var proposedSend = ProposedIssue{
	Title:        "Send the site three soil chemistry & notes",
	Assignee:     "Ada Example <ada@example.com>",
	IntakeID:     "019fda81-83cf-72d1-bd4a-f55b6715f8af",
	MeetingLabel: "2026-07-02 Trial readout: maize nitrogen",
}

func proposalPage(proposals Proposals, team string) *Page {
	corpus := rosteredCorpus{docs: []Document{meeting("Trial readout", "sha256:aa", "jamie", "2026-07-02", "ada@acme.example")}}
	return NewPage(NewAnswers(corpus, nil), nil).WithProposals(proposals, team)
}

var linearHref = regexp.MustCompile(`href="(https://linear\.app/[^"]*)"`)

// A proposal is drawn with its words, its assignee as the recorder named
// them and the line saying whose unverified claim it is; its one action is
// Linear's new-issue form, whose decoded title is the proposal's words and
// whose description carries the meeting's label, its page and the intake ID.
func TestAProposedIssueLinksLinearsFormPrefilledWithItsProvenance(t *testing.T) {
	page := proposalPage(&heldProposals{issues: []ProposedIssue{proposedSend}}, "ENG")
	body := getAs(t, page, "ada@acme.example", "/show?locator=sha256:aa").Body.String()
	for _, want := range []string{"Send the site three soil chemistry &amp; notes", `title="Assignee as Jamie named them: Ada Example &lt;ada@example.com&gt;">Ada Example</span>`, "Proposed by Jamie from this meeting, unverified"} {
		if !strings.Contains(body, want) {
			t.Errorf("the meeting's page lacks %q", want)
		}
	}
	links := linearHref.FindAllStringSubmatch(body, -1)
	if len(links) != 1 {
		t.Fatalf("the page links Linear %d times, want once: %v", len(links), links)
	}
	link, err := url.Parse(html.UnescapeString(links[0][1]))
	if err != nil {
		t.Fatal(err)
	}
	if link.Host != "linear.app" || link.Path != "/team/ENG/new" {
		t.Errorf("the link is %s, want Linear's new-issue form for ENG", link)
	}
	query := link.Query()
	if got := query.Get("title"); got != proposedSend.Title {
		t.Errorf("the decoded title = %q, want %q", got, proposedSend.Title)
	}
	description := query.Get("description")
	for _, want := range []string{
		"Proposed by Jamie from this meeting, unverified",
		"Assignee as Jamie named them: Ada Example <ada@example.com>",
		"Meeting: " + proposedSend.MeetingLabel,
		"Page: http://example.com/show?locator=sha256%3Aaa",
		"Intake ID: " + proposedSend.IntakeID,
	} {
		if !strings.Contains(description, want) {
			t.Errorf("the decoded description %q lacks %q", description, want)
		}
	}
	if len(query) != 2 {
		t.Errorf("the link prefills %v, want the title and description alone", query)
	}
}

// Nobody known is asked for no proposals and shown none, whatever the page
// was drawn from.
func TestAnUnidentifiedReaderSeesNoProposals(t *testing.T) {
	proposals := &heldProposals{issues: []ProposedIssue{proposedSend}}
	corpus := publicMeeting{meeting("Trial readout", "sha256:aa", "jamie", "2026-07-02", "ada@acme.example")}
	page := NewPage(NewAnswers(corpus, nil), nil).WithProposals(proposals, "ENG")
	body := getAs(t, page, "", "/show?locator=sha256:aa").Body.String()
	if !strings.Contains(body, "Trial readout") {
		t.Fatal("the public meeting's page was not drawn")
	}
	if proposals.asked != 0 || strings.Contains(body, "Proposed issues") || strings.Contains(body, "linear.app") {
		t.Errorf("an unidentified reader was shown proposals (asked %d)", proposals.asked)
	}
}

// publicMeeting answers its one meeting to anybody, as a corpus whose
// meetings were public would.
type publicMeeting []Document

func (p publicMeeting) Search(context.Context, string, SearchIn) ([]Hit, error) { return nil, nil }
func (p publicMeeting) List(context.Context) ([]Entry, error)                   { return nil, nil }
func (p publicMeeting) Fetch(_ context.Context, locator string) (Document, bool, error) {
	for _, doc := range p {
		if doc.Locator == locator {
			return doc, true, nil
		}
	}
	return Document{}, false, nil
}

// No team configured draws the proposals unlinked and says why; a failed
// read is said, never drawn as none proposed; none proposed draws nothing.
func TestProposalsWithoutATeamOrUnreadSaySo(t *testing.T) {
	body := getAs(t, proposalPage(&heldProposals{issues: []ProposedIssue{proposedSend}}, " "), "ada@acme.example", "/show?locator=sha256:aa").Body.String()
	if !strings.Contains(body, "No Linear team is configured") || strings.Contains(body, "linear.app") {
		t.Error("a page with no Linear team linked a proposal, or did not say why it linked none")
	}
	body = getAs(t, proposalPage(&heldProposals{err: errors.New("custody unreadable")}, "ENG"), "ada@acme.example", "/show?locator=sha256:aa").Body.String()
	if !strings.Contains(body, "could not be read") {
		t.Error("a failed read of the proposals was not said")
	}
	body = getAs(t, proposalPage(&heldProposals{}, "ENG"), "ada@acme.example", "/show?locator=sha256:aa").Body.String()
	if strings.Contains(body, "Proposed issues") {
		t.Error("a meeting with no proposals drew the section")
	}
}
