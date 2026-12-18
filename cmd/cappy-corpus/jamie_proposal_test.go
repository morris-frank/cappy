package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"html"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	"github.com/morris-frank/cappy/internal/intake/adapter/jamie"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/meeting/adapter/docstore"
	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	meetingcontract "github.com/morris-frank/cappy/internal/meeting/contract"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/iap"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	"github.com/morris-frank/cappy/internal/platform/provenance"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// The tasks Jamie extracted from a held meeting read as proposed issues: the
// open ones only, each the recorder's inference from the held bytes, the same
// on every read. A meeting whose answer carried no tasks proposes none. The
// read writes nothing to custody and asks Jamie, or anything, for nothing.
func TestJamieTasksReadAsProposedIssuesAndWriteNothing(t *testing.T) {
	a := newJamieAccountFrom(t, filepath.Join("..", "..", "testdata", "jamie-tasks"))
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "jamie"}, &stdout, &stderr); code != 0 {
		t.Fatalf("capture pull jamie = %d; stderr = %s", code, stderr.String())
	}
	ctx := context.Background()
	store := artifactstore.New(localfs.New(a.data), nil)
	keys, err := store.List(ctx, intakedomain.SourceKindJamie)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := readCaptures(ctx, store, keys)
	if err != nil {
		t.Fatal(err)
	}
	zone, err := operatorZone()
	if err != nil {
		t.Fatal(err)
	}
	fetched, before := len(a.fetched), custodySnapshot(t, a.data)

	byMeeting := map[string][][]meetingapp.ProposedIssue{}
	var tasksRow storedCapture
	for _, row := range rows {
		for range 2 {
			proposals, err := jamieProposals(ctx, store, row, zone)
			if err != nil {
				t.Fatalf("jamieProposals(%s) = %v", row.key, err)
			}
			byMeeting[row.intake.Source.Locator] = append(byMeeting[row.intake.Source.Locator], proposals)
		}
		if row.intake.Source.Locator == "jamie/meetings/mtg_tasks" {
			tasksRow = row
		}
	}
	if len(byMeeting) != 2 {
		t.Fatalf("read %d held meetings, want both fixtures'", len(byMeeting))
	}

	inferred := provenance.Block{Claim: provenance.Inferred, Model: "meetjamie.ai", Inputs: []string{tasksRow.intake.Artifact.ContentHash}}
	proposed := func(title string, assignee *meetingdomain.Assignee) meetingapp.ProposedIssue {
		return meetingapp.ProposedIssue{
			Proposal: meetingdomain.Proposal{Title: title, Assignee: assignee},
			IntakeID: string(tasksRow.intake.ID), MeetingID: "mtg_tasks", MeetingLabel: "2026-07-02 Trial readout: maize nitrogen",
			Provenance: inferred,
		}
	}
	want := []meetingapp.ProposedIssue{
		proposed("Send the site three soil chemistry to the trial lead", &meetingdomain.Assignee{Name: "Ada Example", Email: "ada@example.com"}),
		proposed("Check whether site two's sampling protocol matched the other sites", nil),
	}
	reads := byMeeting["jamie/meetings/mtg_tasks"]
	if !reflect.DeepEqual(reads[0], want) {
		t.Errorf("proposals = %+v\nwant %+v", reads[0], want)
	}
	if !reflect.DeepEqual(reads[1], reads[0]) {
		t.Errorf("a second read of the same bytes proposed %+v, want %+v", reads[1], reads[0])
	}
	if none := byMeeting["jamie/meetings/mtg_notasks"]; none[0] != nil || none[1] != nil {
		t.Errorf("a meeting with no tasks proposed %+v", none)
	}

	if after := custodySnapshot(t, a.data); !reflect.DeepEqual(after, before) {
		t.Errorf("reading proposals changed custody:\nbefore %v\nafter  %v", before, after)
	}
	if len(a.fetched) != fetched {
		t.Errorf("reading proposals asked Jamie for %v", a.fetched[fetched:])
	}
}

// custodySnapshot is every file under root by path, with its bytes' hash.
func custodySnapshot(t *testing.T, root string) map[string][32]byte {
	t.Helper()
	files := map[string][32]byte{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		body, err := os.ReadFile(path)
		files[path] = sha256.Sum256(body)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// recordedTransport records every request handed to it and answers none.
type recordedTransport struct {
	mu   sync.Mutex
	sent []string
}

func (r *recordedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent = append(r.sent, req.Method+" "+req.URL.String())
	return nil, errors.New("no request leaves the listener")
}

// A held Jamie meeting's page, served behind IAP, shows an attendee the open
// tasks Jamie extracted, each linked to Linear's new-issue form for the
// configured team, carrying the intake ID; a reader the roster does not grant
// is shown none, and the port answers them none even handed the meeting. No
// request leaves the listener while the page renders: neither Jamie nor
// anything through the process's default transport is asked anything.
func TestAHeldMeetingsPageLinksJamiesProposalsToLinearForItsAttendeesAlone(t *testing.T) {
	a := newJamieAccountFrom(t, filepath.Join("..", "..", "testdata", "jamie-tasks"))
	var stdout, stderr bytes.Buffer
	for _, args := range [][]string{{"capture", "pull", "jamie"}, {"corpus", "rebuild"}} {
		if code := execute(args, &stdout, &stderr); code != 0 {
			t.Fatalf("%v = %d; stderr = %s", args, code, stderr.String())
		}
	}
	writeSearchConfig(t, a.data, "[serve]\nlinear_team = \"ENG\"\n")
	ctx := context.Background()
	data := localfs.New(a.data)
	locator, intakeID := heldMeetingWithTasks(t, data)

	keys := newIAPKeys(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	addr := startServeWith(t, corpusServeOptions{iapKeysURL: keys.url})

	outbound := &recordedTransport{}
	defaultTransport := http.DefaultTransport
	http.DefaultTransport = outbound
	t.Cleanup(func() { http.DefaultTransport = defaultTransport })
	fetched := len(a.fetched)
	listener := &http.Client{Transport: &http.Transport{}}
	show := func(reader string) (int, string) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/show?locator="+url.QueryEscape(locator), nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set(iap.Header, keys.assertion(t, reader))
		resp, err := listener.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}

	status, body := show("mara@example.com")
	if status != http.StatusOK {
		t.Fatalf("an attendee's meeting page = %d: %s", status, body)
	}
	for _, want := range []string{"Send the site three soil chemistry to the trial lead", "Check whether site two&#39;s sampling protocol matched the other sites", "Assignee as Jamie named them: Ada Example", "Proposed by Jamie from this meeting, unverified"} {
		if !strings.Contains(body, want) {
			t.Errorf("the attendee's meeting page lacks %q", want)
		}
	}
	links := regexp.MustCompile(`href="(https://linear\.app/team/ENG/new\?[^"]*)"`).FindAllStringSubmatch(body, -1)
	if len(links) != 2 {
		t.Fatalf("the page links Linear %d times, want once per open task", len(links))
	}
	link, err := url.Parse(html.UnescapeString(links[0][1]))
	if err != nil {
		t.Fatal(err)
	}
	if title := link.Query().Get("title"); title != "Send the site three soil chemistry to the trial lead" {
		t.Errorf("the decoded title = %q", title)
	}
	description := link.Query().Get("description")
	for _, want := range []string{"Intake ID: " + intakeID, "Meeting: 2026-07-02 Trial readout: maize nitrogen", "Page: http://" + addr + "/show?locator=" + url.QueryEscape(locator)} {
		if !strings.Contains(description, want) {
			t.Errorf("the decoded description %q lacks %q", description, want)
		}
	}

	if status, body := show("bo@example.com"); status != http.StatusNotFound || strings.Contains(body, "linear.app") {
		t.Errorf("a reader the roster does not grant = %d, linking Linear %v; want 404 and none", status, strings.Contains(body, "linear.app"))
	}
	if len(outbound.sent) != 0 || len(a.fetched) != fetched {
		t.Errorf("rendering the page sent %v and asked Jamie for %v", outbound.sent, a.fetched[fetched:])
	}

	// The port decides afresh: handed the meeting and its captures, it
	// answers an ungranted reader none, and nobody known nothing.
	zone, err := operatorZone()
	if err != nil {
		t.Fatal(err)
	}
	port := pageProposals{data: data, zone: zone}
	held := heldJamieCaptures(t, data)
	doc := corpusapp.Document{Locator: locator, Metadata: &corpusapp.Metadata{}}
	for reader, want := range map[string]int{"mara@example.com": 2, "bo@example.com": 0, "": 0} {
		readerCtx := ctx
		if reader != "" {
			readerCtx = corpusapp.WithReader(ctx, reader)
		}
		got, err := port.Proposed(readerCtx, doc, held)
		if err != nil || len(got) != want {
			t.Errorf("proposals for %q = %d, %v; want %d", reader, len(got), err, want)
		}
	}

	// Held, a second showing reads nothing, and still decides access.
	counted := &countingStore{Store: data}
	port = pageProposals{data: counted, zone: zone, held: newHeldProposals()}
	for round := range 2 {
		before := counted.reads()
		for reader, want := range map[string]int{"mara@example.com": 2, "bo@example.com": 0} {
			got, err := port.Proposed(corpusapp.WithReader(ctx, reader), doc, held)
			if err != nil || len(got) != want {
				t.Errorf("held proposals for %q = %d, %v; want %d", reader, len(got), err, want)
			}
		}
		if read := counted.reads() - before; round == 1 && read != 0 {
			t.Errorf("a second showing made %d reads, want 0", read)
		}
	}
}

// heldMeetingWithTasks is the stored meeting assembled from Jamie's
// mtg_tasks, by its locator, and that capture's intake ID.
func heldMeetingWithTasks(t *testing.T, data objectstore.Store) (string, string) {
	t.Helper()
	ctx := context.Background()
	hashes, err := docstore.NewReader(data).List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, hash := range hashes {
		body, err := docstore.NewReader(data).Read(ctx, hash)
		if err != nil {
			t.Fatal(err)
		}
		stored, err := meetingcontract.Decode(hash, body)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(stored.Meeting.Title, "maize nitrogen") {
			for _, part := range stored.Meeting.Parts {
				if part.MediaType == jamie.MediaType {
					return hash, part.IntakeID
				}
			}
		}
	}
	t.Fatalf("no stored meeting of mtg_tasks among %v", hashes)
	return "", ""
}

// heldJamieCaptures is every held Jamie capture as Holdings lists it.
func heldJamieCaptures(t *testing.T, data objectstore.Store) []corpusapp.HeldCapture {
	t.Helper()
	ctx := context.Background()
	store := artifactstore.New(data, nil)
	keys, err := store.List(ctx, intakedomain.SourceKindJamie)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := readCaptures(ctx, store, keys)
	if err != nil {
		t.Fatal(err)
	}
	var held []corpusapp.HeldCapture
	for _, row := range rows {
		held = append(held, heldOf(row.key, row.intake).HeldCapture)
	}
	return held
}
