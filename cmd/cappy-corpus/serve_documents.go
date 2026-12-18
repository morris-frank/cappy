package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/steptrace"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// projectedPrefixes are the data root's directories the live projection
// reads: captures and their summaries (intake), meeting documents and
// overrides (meetings), extracted markdown (extractions) and the Slack
// directory (messages). A reader of another prefix added to the projection
// is added here, or a write under it is answered late.
var projectedPrefixes = []string{"intake", "meetings", "extractions", "messages"}

// stampRacy is how recent a directory's time may be before a stamp holding it
// cannot tell a second write in the same tick from none: a filesystem's time
// is as coarse as a second (HFS+), and a kernel's clock tick besides.
const stampRacy = 2 * time.Second

// projectedCorpus is serve's copy of the live projection over a data root
// directory, for --operator and any serve with no corpus index held: every
// document before any reader's rule, rebuilt only when the root changed.
//
// Projected, not listed: a workstation with no corpus database answers its
// own upload or filed transcript at once, never a pass later. Changed is read from the prefixes' directories' times, never
// objectstore's Digests, which on a directory hash every file under the
// prefix, recordings included: every writer of the store publishes by rename
// (localfs, atomicfile), which moves its directory's time, and a stamp
// taken before the projection reads anything means a read that starts after
// a write sees it. A file edited in place moves no directory, and is not a
// write this store makes.
type projectedCorpus struct {
	root string
	// excluded is serve --excluded's: hidden meetings projected too, each
	// tagged with why.
	excluded bool

	mu sync.Mutex
	// stamp is what the root's directories said when docs was projected,
	// "" when docs may not be answered again.
	stamp string
	docs  []projectedDocument
}

// projectedDocument is one document and what its reader's rule reads:
// participants for a meeting, the capture for anything else.
type projectedDocument struct {
	corpusapp.Document
	meeting      bool
	participants []meetingdomain.Participant
	capture      intakedomain.Intake
}

func newProjectedCorpus(root string) *projectedCorpus {
	return &projectedCorpus{root: root}
}

// load answers the projection held where the root still says what it said
// when it was taken, and projects it afresh otherwise. One projection runs at
// a time, so requests arriving together wait for the one.
func (c *projectedCorpus) load(ctx context.Context, stderr io.Writer) ([]projectedDocument, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	stamp, settled, err := c.stampNow()
	if err != nil {
		return nil, err
	}
	if c.stamp != "" && stamp == c.stamp {
		steptrace.Count(ctx, "projection.hit")
		return c.docs, nil
	}
	steptrace.Count(ctx, "projection.miss")
	docs, err := projectCorpus(ctx, stderr, c.excluded)
	if err != nil {
		return nil, err
	}
	c.docs, c.stamp = docs, ""
	if settled {
		c.stamp = stamp
	}
	return docs, nil
}

// stampNow is every directory under projectedPrefixes with its time, and
// whether all of them are older than stampRacy.
func (c *projectedCorpus) stampNow() (string, bool, error) {
	var stamp strings.Builder
	settled := true
	for _, prefix := range projectedPrefixes {
		older, err := stampDir(&stamp, filepath.Join(c.root, prefix), time.Now().Add(-stampRacy))
		if err != nil {
			return "", false, fmt.Errorf("stamp %s: %w", prefix, err)
		}
		settled = settled && older
	}
	return stamp.String(), settled, nil
}

// stampDir writes dir's time and then its subdirectories' to stamp, and
// answers whether every one is before horizon; an absent dir is written as
// nothing. Its entries are read in the order the directory holds them and
// only its subdirectories' names sorted: intake's thousands of files are
// counted, never ordered, which filepath.WalkDir would.
func stampDir(stamp *strings.Builder, dir string, horizon time.Time) (bool, error) {
	f, err := os.Open(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return false, err
	}
	entries, err := f.ReadDir(-1)
	_ = f.Close()
	if err != nil {
		return false, err
	}
	fmt.Fprintf(stamp, "%s\x00%d\n", dir, info.ModTime().UnixNano())
	settled := info.ModTime().Before(horizon)
	var subdirs []string
	for _, entry := range entries {
		if entry.IsDir() {
			subdirs = append(subdirs, entry.Name())
		}
	}
	slices.Sort(subdirs)
	for _, name := range subdirs {
		older, err := stampDir(stamp, filepath.Join(dir, name), horizon)
		if err != nil {
			return false, err
		}
		settled = settled && older
	}
	return settled, nil
}

// projectCorpus is the live projection whole, in documents' order: the
// meetings, then the conversations, then the library. excluded keeps the
// meetings an exclude in force hides, Metadata.Excluded saying why.
func projectCorpus(ctx context.Context, stderr io.Writer, excluded bool) ([]projectedDocument, error) {
	endConversations := steptrace.Step(ctx, "conversations")
	conversations, names, err := conversationRows(ctx, stderr)
	endConversations()
	if err != nil {
		return nil, err
	}
	data, err := dataStore()
	if err != nil {
		return nil, err
	}
	endMeetings := steptrace.Step(ctx, "meetingProjection")
	meetings, hidden, err := meetingRowsIn(ctx, data, stderr, excluded)
	endMeetings()
	if err != nil {
		return nil, err
	}
	filed, err := filings(ctx, data)
	if err != nil {
		return nil, err
	}
	endLibrary := steptrace.Step(ctx, "library")
	library, err := libraryRows(ctx, data, meetings, stderr)
	endLibrary()
	if err != nil {
		return nil, err
	}
	defer steptrace.Step(ctx, "documentBuild")()
	docs := make([]projectedDocument, 0, len(meetings)+len(conversations)+len(library))
	for _, row := range meetings {
		doc := corpusDocument(meetingDocument(row, filed))
		doc.Metadata = meetingMetadata(row, filed)
		if reason, ok := hidden[row.MeetingHash]; ok {
			doc.Metadata.Excluded = exclusion(reason)
		}
		docs = append(docs, projectedDocument{Document: doc, meeting: true, participants: row.Meeting.Participants})
	}
	for _, row := range conversations {
		docs = append(docs, projectedDocument{Document: corpusDocument(conversationDocument(row, names)), capture: row.Intake})
	}
	cards := libraryCards(ctx, data, library, stderr)
	for i, row := range library {
		doc := corpusDocument(conversationDocument(row, intakedomain.SlackNames{}))
		doc.Citation = cards[i].Citation
		docs = append(docs, projectedDocument{Document: doc, capture: row.Intake})
	}
	return docs, nil
}

// projectedDocuments is documents over the live projection, held where p
// holds one: each reader's rule applied to it per request.
func (p teamCorpus) projectedDocuments(ctx context.Context, shared map[string]bool) ([]corpusapp.Document, error) {
	var projected []projectedDocument
	var err error
	if p.projected != nil {
		projected, err = p.projected.load(ctx, p.stderr)
	} else {
		projected, err = projectCorpus(ctx, p.stderr, false)
	}
	if err != nil {
		return nil, err
	}
	defer steptrace.Step(ctx, "readerRule")()
	var docs []corpusapp.Document
	for _, doc := range projected {
		if doc.meeting && p.mayReadMeeting(ctx, doc.participants) || !doc.meeting && (p.mayReadConversation(ctx, doc.capture) || readsShared(shared, doc.capture.Source.Kind, doc.Locator)) {
			docs = append(docs, doc.Document)
		}
	}
	return docs, nil
}

// exclusion tags a hidden meeting: deleted where Jamie withdrew it
// (hideWithdrawn), excluded for any other exclude.
func exclusion(reason string) *corpusapp.Exclusion {
	tag := "excluded"
	if reason == withdrawnReason {
		tag = "deleted"
	}
	return &corpusapp.Exclusion{Tag: tag, Reason: reason}
}
