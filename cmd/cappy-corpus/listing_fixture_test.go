package main

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strings"
	"sync/atomic"
	"time"

	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	searchdomain "github.com/morris-frank/cappy/internal/search/domain"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// The readers of the synthetic corpus, each a different slice of it: ada
// attends about half the meetings, bob and cy a few, the stranger none, the
// admin reads all, and nobody is the public's.
const (
	fixtureAda      = "ada@acme.example"
	fixtureBob      = "bob@acme.example"
	fixtureCy       = "cy@acme.example"
	fixtureStranger = "stranger@elsewhere.example"
	fixtureAdmin    = "root@acme.example"
)

var fixtureReaders = []string{fixtureAda, fixtureBob, fixtureCy, fixtureStranger, fixtureAdmin, ""}

// fixtureToday is the day the synthetic corpus ends on.
var fixtureToday = time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)

// fixturePeople attend the corpus's meetings and conversations, so a reader's
// share of them is the attendee rule's.
var fixturePeople = []string{fixtureAda, fixtureAda, fixtureBob, fixtureCy, "dee@acme.example", "eli@acme.example", "fay@partner.example", "gus@acme.example"}

// syntheticCorpus is a deterministic corpus of total entries as a hosted
// pass wrote it: about a quarter meetings, the rest conversations and
// library documents of every source serve lists, most a few KB of markdown
// and bigDocs of them 100–300 KB, many sharing a day or having none.
func syntheticCorpus(total, bigDocs int) *indexedCorpus {
	rng := rand.New(rand.NewPCG(7, 11))
	corpus := &indexedCorpus{}
	big := func(i int) bool { return bigDocs > 0 && i%(total/bigDocs) == 0 }
	body := func(i int, small int) string {
		if big(i) {
			return filler(rng, 100_000+rng.IntN(200_000))
		}
		return filler(rng, small)
	}
	day := func(i int) string {
		if i%13 == 0 {
			return "" // no day stated: unknown, never today
		}
		return fixtureToday.AddDate(0, 0, -rng.IntN(400)).Format(time.DateOnly)
	}
	people := func(n int) []string {
		picked := map[string]bool{}
		for len(picked) < n {
			picked[fixturePeople[rng.IntN(len(fixturePeople))]] = true
		}
		var out []string
		for _, p := range fixturePeople {
			if picked[p] && !contains(out, p) {
				out = append(out, p)
			}
		}
		return out
	}

	meetings := total / 4
	for i := range meetings {
		var participants []meetingdomain.Participant
		for _, handle := range people(2 + rng.IntN(3)) {
			participants = append(participants, meetingdomain.Participant{DisplayName: handle, Handle: handle})
		}
		date := day(i)
		locator := fmt.Sprintf("sha256:%064x", i)
		corpus.Meetings = append(corpus.Meetings, indexedMeeting{
			Document:     searchdomain.Document{Source: "jamie", Title: fmt.Sprintf("Meeting %d", i), Locator: locator, Markdown: "# Meeting " + fmt.Sprint(i) + "\n\n" + body(i, 3_000)},
			Participants: participants,
			Metadata:     &corpusapp.Metadata{Date: date, Sources: []string{"jamie"}, Participants: handles(participants)},
		})
	}

	conversation := func(kind intakedomain.SourceKind, count int, library bool) {
		for i := range count {
			var participants []intakedomain.Participant
			for _, handle := range people(1 + rng.IntN(3)) {
				participants = append(participants, intakedomain.Participant{DisplayName: handle, Handle: handle})
			}
			date := day(i + len(corpus.Conversations))
			head := "---\ntype: note\n"
			if date != "" {
				head += "date: " + date + "\n"
			}
			head += "threadHeld: 3\n---\n"
			title := fmt.Sprintf("%s item %d", kind, i)
			item := indexedConversation{
				Document:     searchdomain.Document{Source: string(kind), Title: title, Locator: fmt.Sprintf("%s/%d.md", kind, i), Markdown: head + "# " + title + "\n\n" + body(i, 1_500)},
				Kind:         kind,
				Participants: participants,
			}
			if kind == intakedomain.SourceKindLiterature || kind == intakedomain.SourceKindZotero {
				item.Citation = &corpusapp.Citation{Publication: "Journal of Fixtures", Published: date}
			}
			if library {
				corpus.Library = append(corpus.Library, item)
			} else {
				corpus.Conversations = append(corpus.Conversations, item)
			}
		}
	}
	rest := total - meetings
	conversation(intakedomain.SourceKindSlack, rest*28/100, false)
	conversation(intakedomain.SourceKindHubSpot, rest*4/100, false)
	conversation(intakedomain.SourceKindSessions, rest*1/100, false)
	conversation(intakedomain.SourceKindFeed, rest*40/100, true)
	conversation(intakedomain.SourceKindLiterature, rest*15/100, true)
	conversation(intakedomain.SourceKindZotero, rest*8/100, true)
	conversation(intakedomain.SourceKindLink, rest*4/100, true)
	return corpus
}

func handles(participants []meetingdomain.Participant) []string {
	var out []string
	for _, p := range participants {
		out = append(out, p.Handle)
	}
	return out
}

func contains(items []string, item string) bool {
	for _, i := range items {
		if i == item {
			return true
		}
	}
	return false
}

var fixtureWords = strings.Fields("nitrogen plot trial sample assay reads genome soil carbon microbial sequencing yield field mapping protocol buffer extraction batch result review")

// filler is about size bytes of paragraphs of words, a blank line between.
func filler(rng *rand.Rand, size int) string {
	var b strings.Builder
	for b.Len() < size {
		for range 40 {
			b.WriteString(fixtureWords[rng.IntN(len(fixtureWords))])
			b.WriteByte(' ')
		}
		b.WriteString("\n\n")
	}
	return b.String()
}

// countingStore is a data store that counts the reads it is asked and waits
// delay before each, as a bucket does: the cost a request pays for a read
// that is not cached.
type countingStore struct {
	objectstore.Store
	delay       time.Duration
	gets, lists atomic.Int64
}

func (c *countingStore) Get(ctx context.Context, key string) (objectstore.Object, error) {
	c.gets.Add(1)
	time.Sleep(c.delay)
	return c.Store.Get(ctx, key)
}

func (c *countingStore) List(ctx context.Context, prefix string) ([]string, error) {
	c.lists.Add(1)
	time.Sleep(c.delay)
	return c.Store.List(ctx, prefix)
}

func (c *countingStore) Digests(ctx context.Context, prefix string) (map[string]objectstore.Digest, error) {
	c.lists.Add(1)
	time.Sleep(c.delay)
	return c.Store.Digests(ctx, prefix)
}

func (c *countingStore) reads() int64 { return c.gets.Load() + c.lists.Load() }
