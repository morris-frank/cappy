package app_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/app"
	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
)

// captureReader is a store of captures by kind, and the failures either half
// of the port can have.
type captureReader struct {
	byKind map[domain.SourceKind][]string
	// undecodable is the keys whose record will not read back.
	undecodable map[string]bool
	listErr     error
	// intakes and bytes, where a test states them; a key with no intake reads
	// back as the one Slack message below.
	intakes map[string]domain.Intake
	bytes   map[string]string
}

func (r captureReader) List(_ context.Context, kind domain.SourceKind) ([]string, error) {
	if r.listErr != nil {
		return nil, r.listErr
	}
	return r.byKind[kind], nil
}

func (r captureReader) Capture(_ context.Context, key string) (domain.Intake, error) {
	if r.undecodable[key] {
		return domain.Intake{}, errors.New("sidecar schemaVersion 9, this cappy writes 1")
	}
	if intake, ok := r.intakes[key]; ok {
		return intake, nil
	}
	return domain.Intake{
		ID:         domain.IntakeID("019fda81-83cf-72d1-bd4a-f55b6715f8ae"),
		Source:     domain.Source{Kind: domain.SourceKindSlack, Locator: key},
		CapturedAt: time.Date(2026, 8, 4, 10, 0, 0, 0, time.UTC),
		Artifact: domain.CapturedArtifact{
			Ref: artifact.Ref{Kind: "message", Location: "/data/" + key, ContentHash: "sha256:abc", MediaType: "application/json"},
		},
	}, nil
}

func (r captureReader) Read(_ context.Context, key string) ([]byte, error) {
	if raw, ok := r.bytes[key]; ok {
		return []byte(raw), nil
	}
	return nil, errors.New("artifactstore: read /data/" + key + ": object not found")
}

// message is one stored message as its connector records it: the thread or
// channel as the series, the sender, and the instant the source stated.
func message(kind domain.SourceKind, key, series, sender string, minute int) domain.Intake {
	return domain.Intake{
		ID:         domain.IntakeID("019fda81-83cf-72d1-bd4a-f55b6715f8ae"),
		Source:     domain.Source{Kind: kind, Locator: key},
		CapturedAt: time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC),
		Artifact: domain.CapturedArtifact{
			Ref: artifact.Ref{Kind: "message", Location: "/data/" + key, MediaType: "application/json"},
		},
		Association: domain.Association{
			SeriesKey:  series,
			OccurredAt: time.Date(2026, 9, 1, 12, minute, 0, 0, time.UTC),
			Participants: []domain.Participant{
				{Handle: "U0" + sender, DisplayName: sender, Role: "sender"},
			},
		},
	}
}

// words is what the pane is handed for one row: its thread's texts in order.
func words(t *testing.T, rows []domain.CaptureRow, key string) []string {
	t.Helper()
	for _, row := range rows {
		if row.Key == key {
			texts := make([]string, 0, len(row.Thread))
			for _, m := range row.Thread {
				texts = append(texts, m.Author+": "+m.Text)
			}
			return texts
		}
	}
	t.Fatalf("no row for %s", key)
	return nil
}

// A Slack thread is the channel and the thread_ts in the bytes — which the
// channel alone is not — so a reply finds its parent and a message beside
// them in the same channel is a thread of its own.
func TestASlackThreadIsTheMessagesSharingItsThreadTS(t *testing.T) {
	const parent, reply, beside = "slack/C0INTAKE/1", "slack/C0INTAKE/2", "slack/C0INTAKE/3"
	reader := captureReader{
		byKind: map[domain.SourceKind][]string{domain.SourceKindSlack: {reply, beside, parent}},
		intakes: map[string]domain.Intake{
			parent: message(domain.SourceKindSlack, parent, "C0INTAKE", "tilly", 0),
			reply:  message(domain.SourceKindSlack, reply, "C0INTAKE", "otto", 5),
			beside: message(domain.SourceKindSlack, beside, "C0INTAKE", "nils", 3),
		},
		bytes: map[string]string{
			parent: `{"text":"Delivery arrived. 24 bags.","ts":"1756728000.000100","thread_ts":"1756728000.000100"}`,
			reply:  `{"text":"Logged as A1..A12.","ts":"1756728300.000200","thread_ts":"1756728000.000100"}`,
			beside: `{"text":"Coordinates are in the mail.","ts":"1756728180.000400"}`,
		},
	}

	projection, err := app.NewCorpusProjector(reader).Project(context.Background())
	if err != nil {
		t.Fatalf("Project() error = %v", err)
	}
	want := []string{"tilly: Delivery arrived. 24 bags.", "otto: Logged as A1..A12."}
	for _, key := range []string{parent, reply} {
		if got := words(t, projection.Rows, key); !equal(got, want) {
			t.Errorf("%s's thread = %q, want %q", key, got, want)
		}
	}
	if got := words(t, projection.Rows, beside); !equal(got, []string{"nils: Coordinates are in the mail."}) {
		t.Errorf("a message in no thread was handed %q, want itself alone", got)
	}
}

// A HubSpot thread is the conversation the connector recorded as the series,
// and HubSpot's own claim that it truncated a text travels with the text.
func TestAHubSpotThreadIsTheMessagesOfItsConversation(t *testing.T) {
	const asked, answered, other = "hubspot/7/1", "hubspot/7/2", "hubspot/8/1"
	reader := captureReader{
		byKind: map[domain.SourceKind][]string{domain.SourceKindHubSpot: {answered, other, asked}},
		intakes: map[string]domain.Intake{
			asked:    message(domain.SourceKindHubSpot, asked, "176347007", "Anke Riedel", 0),
			answered: message(domain.SourceKindHubSpot, answered, "176347007", "Acme Support", 9),
			other:    message(domain.SourceKindHubSpot, other, "176347008", "Jonas Weber", 4),
		},
		bytes: map[string]string{
			asked:    `{"text":"Wann liegt die Auswertung vor?","truncationStatus":"NOT_TRUNCATED"}`,
			answered: `{"text":"Ende der Woche.","truncationStatus":"TRUNCATED_TO_MOST_RECENT_REPLY"}`,
			other:    `{"text":"Kurze Frage zum Probenversand."}`,
		},
	}

	projection, err := app.NewCorpusProjector(reader).Project(context.Background())
	if err != nil {
		t.Fatalf("Project() error = %v", err)
	}
	want := []string{"Anke Riedel: Wann liegt die Auswertung vor?", "Acme Support: Ende der Woche."}
	if got := words(t, projection.Rows, asked); !equal(got, want) {
		t.Errorf("the thread = %q, want %q", got, want)
	}
	for _, row := range projection.Rows {
		if row.Key != asked {
			continue
		}
		if row.Thread[0].Truncated || !row.Thread[1].Truncated {
			t.Errorf("truncation = %v, %v; want only HubSpot's truncated reply marked",
				row.Thread[0].Truncated, row.Thread[1].Truncated)
		}
	}
}

// A capture whose bytes will not read keeps its row and says why, where an
// undecodable record has nothing to draw a row from. Only messages are read:
// a huddle's notes are bytes nothing here can put words to.
func TestACaptureWhoseBytesWillNotReadKeepsItsRowAndSaysWhy(t *testing.T) {
	const missing, notes = "slack/C0INTAKE/1", "slack/C0TRIALS/huddle"
	huddle := message(domain.SourceKindSlack, notes, "C0TRIALS", "otto", 1)
	huddle.Artifact.Kind, huddle.Artifact.MediaType = "huddle_notes", "text/html"
	reader := captureReader{
		byKind: map[domain.SourceKind][]string{domain.SourceKindSlack: {missing, notes}},
		intakes: map[string]domain.Intake{
			missing: message(domain.SourceKindSlack, missing, "C0INTAKE", "tilly", 0),
			notes:   huddle,
		},
	}

	projection, err := app.NewCorpusProjector(reader).Project(context.Background())
	if err != nil {
		t.Fatalf("Project() error = %v", err)
	}
	if len(projection.Rows) != 2 || len(projection.Unreadable) != 0 {
		t.Fatalf("rows = %d, unreadable = %v; want both rows and no lost record",
			len(projection.Rows), projection.Unreadable)
	}
	for _, row := range projection.Rows {
		switch row.Key {
		case missing:
			if row.Unread == "" || len(row.Thread) != 0 {
				t.Errorf("unread bytes: Unread = %q, Thread = %v; want the reason and no words", row.Unread, row.Thread)
			}
		case notes:
			if row.Unread != "" {
				t.Errorf("a huddle's notes were read: %q", row.Unread)
			}
		}
	}
}

func equal(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

// The projection reads every conversation kind, and reads nothing else: the
// kinds are the corpus's own rule rather than a caller's argument.
func TestTheProjectionReadsEveryConversationKindAndNothingElse(t *testing.T) {
	reader := captureReader{byKind: map[domain.SourceKind][]string{
		domain.SourceKindSlack:   {"slack/one"},
		domain.SourceKindHubSpot: {"hubspot/one"},
		domain.SourceKindTeams:   {"teams/one"},
	}}

	projection, err := app.NewCorpusProjector(reader).Project(context.Background())
	if err != nil {
		t.Fatalf("Project() error = %v", err)
	}
	if projection.Captures != 2 || len(projection.Rows) != 2 {
		t.Fatalf("projected %d of %d captures, want the two conversation ones",
			len(projection.Rows), projection.Captures)
	}
	for _, row := range projection.Rows {
		if row.Key == "teams/one" {
			t.Error("a Teams capture reached the conversation corpus")
		}
	}
}

// One record that will not read is that capture's own problem, reported and
// skipped. Losing the rest of the corpus to it would be the browser's worst
// failure: a reader cannot tell a short list from a complete one.
func TestAnUnreadableRecordIsReportedAndCostsNobodyTheRest(t *testing.T) {
	reader := captureReader{
		byKind:      map[domain.SourceKind][]string{domain.SourceKindSlack: {"slack/one", "slack/two"}},
		undecodable: map[string]bool{"slack/one": true},
	}

	projection, err := app.NewCorpusProjector(reader).Project(context.Background())
	if err != nil {
		t.Fatalf("Project() error = %v", err)
	}
	if len(projection.Rows) != 1 || projection.Rows[0].Key != "slack/two" {
		t.Errorf("rows = %v, want the one that read", projection.Rows)
	}
	if len(projection.Unreadable) != 1 || projection.Unreadable[0].Key != "slack/one" {
		t.Fatalf("Unreadable = %v, want the capture that did not read", projection.Unreadable)
	}
	if projection.Unreadable[0].Reason == "" {
		t.Error("the unreadable capture carries no reason, which is the half a reader can act on")
	}
}

// The store failing is not one capture's problem, and the pass stops rather
// than showing a corpus short by an unknown amount for a reason that has
// nothing to do with the captures.
func TestAStoreThatWillNotListStopsThePass(t *testing.T) {
	reader := captureReader{listErr: errors.New("bucket unreachable")}

	if _, err := app.NewCorpusProjector(reader).Project(context.Background()); err == nil {
		t.Fatal("Project() error = nil, want the store's failure")
	}
}

// An empty store is the ordinary first run.
func TestAnEmptyStoreProjectsNoRows(t *testing.T) {
	projection, err := app.NewCorpusProjector(captureReader{}).Project(context.Background())
	if err != nil {
		t.Fatalf("Project() error = %v", err)
	}
	if projection.Captures != 0 || len(projection.Rows) != 0 {
		t.Errorf("projection = %+v, want nothing", projection)
	}
}

// people is the People line the projection gave the row under key.
func people(t *testing.T, rows []domain.CaptureRow, key string) string {
	t.Helper()
	for _, row := range rows {
		if row.Key == key {
			return row.People.String()
		}
	}
	t.Fatalf("no row for %s", key)
	return ""
}

// A Slack row names who is talking and where: its own author, then everybody
// else cappy holds a message from in the thread, then the channel — never a
// title Slack did not give.
func TestASlackRowNamesTheThreadsAuthorsAndTheChannel(t *testing.T) {
	const parent, reply = "slack/C0INTAKE/1", "slack/C0INTAKE/2"
	reader := captureReader{
		byKind: map[domain.SourceKind][]string{domain.SourceKindSlack: {reply, parent}},
		intakes: map[string]domain.Intake{
			parent: message(domain.SourceKindSlack, parent, "C0INTAKE", "tilly", 0),
			reply:  message(domain.SourceKindSlack, reply, "C0INTAKE", "otto", 5),
		},
		bytes: map[string]string{
			parent: `{"text":"Delivery arrived.","ts":"1756728000.000100","thread_ts":"1756728000.000100"}`,
			reply:  `{"text":"Logged.","ts":"1756728300.000200","thread_ts":"1756728000.000100"}`,
		},
	}

	projection, err := app.NewCorpusProjector(reader).Project(context.Background())
	if err != nil {
		t.Fatalf("Project() error = %v", err)
	}
	for key, want := range map[string]string{
		parent: "tilly, otto in C0INTAKE",
		reply:  "otto, tilly in C0INTAKE",
	} {
		if got := people(t, projection.Rows, key); got != want {
			t.Errorf("%s names %q, want %q", key, got, want)
		}
	}
}

// A HubSpot row names who wrote and who it went to, and not the subject line
// the preview already carries.
func TestAHubSpotRowNamesTheSenderAndTheRecipients(t *testing.T) {
	const key = "hubspot/7/1"
	intake := message(domain.SourceKindHubSpot, key, "176347007", "Anke Riedel", 0)
	intake.Association.Title = "Auswertung Probenversand"
	intake.Association.Participants = append(intake.Association.Participants,
		domain.Participant{Handle: "support@acme.example", Role: "recipient"},
		domain.Participant{DisplayName: "Jonas Weber", Handle: "jonas@example.com", Role: "recipient"})
	reader := captureReader{
		byKind:  map[domain.SourceKind][]string{domain.SourceKindHubSpot: {key}},
		intakes: map[string]domain.Intake{key: intake},
		bytes:   map[string]string{key: `{"text":"Wann liegt die Auswertung vor?"}`},
	}

	projection, err := app.NewCorpusProjector(reader).Project(context.Background())
	if err != nil {
		t.Fatalf("Project() error = %v", err)
	}
	if got, want := people(t, projection.Rows, key), "Anke Riedel → support@acme.example, Jonas Weber"; got != want {
		t.Errorf("the row names %q, want %q", got, want)
	}
}

// A capture that names nobody says so rather than falling back to its title
// or its locator, which would be the row claiming a name the source never gave.
func TestACaptureThatNamesNobodySaysSo(t *testing.T) {
	const key = "slack/nobody"
	intake := message(domain.SourceKindSlack, key, "", "", 0)
	intake.Association.Participants = nil
	intake.Association.Title = "not a name"
	reader := captureReader{
		byKind:  map[domain.SourceKind][]string{domain.SourceKindSlack: {key}},
		intakes: map[string]domain.Intake{key: intake},
		bytes:   map[string]string{key: `{"text":"hello","ts":"1756728000.000100"}`},
	}

	projection, err := app.NewCorpusProjector(reader).Project(context.Background())
	if err != nil {
		t.Fatalf("Project() error = %v", err)
	}
	if got, want := people(t, projection.Rows, key), "no source named anybody"; got != want {
		t.Errorf("the row names %q, want %q", got, want)
	}
}

// A message a source revised is captured again beside the one held, and the
// browser draws it once: the newest capture of one locator is the row, and its
// words are the newer bytes'.
func TestTwoCapturesOfOneLocatorDrawOneRowWithTheNewerWords(t *testing.T) {
	const locator = "conversations/threads/7/messages/1"
	const held, revised = "hubspot/1-held", "hubspot/1-held.revised"
	older := message(domain.SourceKindHubSpot, locator, "7", "Anke Riedel", 0)
	newer := older
	newer.CapturedAt = older.CapturedAt.Add(24 * time.Hour)
	reader := captureReader{
		byKind:  map[domain.SourceKind][]string{domain.SourceKindHubSpot: {revised, held}},
		intakes: map[string]domain.Intake{held: older, revised: newer},
		bytes: map[string]string{
			held:    `{"text":"Wann liegt die Auswertung vor?"}`,
			revised: `{"text":"Wann liegt die Auswertung vor? (merged)"}`,
		},
	}

	projection, err := app.NewCorpusProjector(reader).Project(context.Background())
	if err != nil {
		t.Fatalf("Project() error = %v", err)
	}
	if len(projection.Rows) != 1 || projection.Rows[0].Key != revised {
		t.Fatalf("rows = %v, want the one revised capture", projection.Rows)
	}
	if got, want := words(t, projection.Rows, revised), []string{"Anke Riedel: Wann liegt die Auswertung vor? (merged)"}; !equal(got, want) {
		t.Errorf("the row's words = %q, want %q", got, want)
	}
	if projection.Captures != 2 {
		t.Errorf("Captures = %d, want both held in custody counted", projection.Captures)
	}
}

// Identical bytes under two locators are two messages, and stay two rows.
func TestDifferentLocatorsWithIdenticalBytesStayTwoRows(t *testing.T) {
	const one, two = "slack/C0INTAKE/1", "slack/C0INTAKE/2"
	reader := captureReader{
		byKind: map[domain.SourceKind][]string{domain.SourceKindSlack: {one, two}},
		intakes: map[string]domain.Intake{
			one: message(domain.SourceKindSlack, one, "C0INTAKE", "tilly", 0),
			two: message(domain.SourceKindSlack, two, "C0INTAKE", "tilly", 1),
		},
		bytes: map[string]string{one: `{"text":"ok","ts":"1"}`, two: `{"text":"ok","ts":"1"}`},
	}

	projection, err := app.NewCorpusProjector(reader).Project(context.Background())
	if err != nil {
		t.Fatalf("Project() error = %v", err)
	}
	if len(projection.Rows) != 2 {
		t.Errorf("rows = %d, want two messages whose bytes happen to match", len(projection.Rows))
	}
}

// A thread holding a revised message shows it once, as its newest capture.
func TestAThreadHoldingARevisedMessageShowsItOnce(t *testing.T) {
	const asked, answered = "conversations/threads/7/messages/1", "conversations/threads/7/messages/2"
	const held, revised, reply = "hubspot/1", "hubspot/1.revised", "hubspot/2"
	older := message(domain.SourceKindHubSpot, asked, "7", "Anke Riedel", 0)
	newer := older
	newer.CapturedAt = older.CapturedAt.Add(time.Hour)
	reader := captureReader{
		byKind: map[domain.SourceKind][]string{domain.SourceKindHubSpot: {held, reply, revised}},
		intakes: map[string]domain.Intake{
			held:    older,
			revised: newer,
			reply:   message(domain.SourceKindHubSpot, answered, "7", "Acme Support", 9),
		},
		bytes: map[string]string{
			held:    `{"text":"Wann?"}`,
			revised: `{"text":"Wann genau?"}`,
			reply:   `{"text":"Freitag."}`,
		},
	}

	projection, err := app.NewCorpusProjector(reader).Project(context.Background())
	if err != nil {
		t.Fatalf("Project() error = %v", err)
	}
	want := []string{"Anke Riedel: Wann genau?", "Acme Support: Freitag."}
	if got := words(t, projection.Rows, reply); !equal(got, want) {
		t.Errorf("the thread = %q, want %q", got, want)
	}
}

// slowReader answers a sidecar only once both reads are in flight, so a
// projector reading one capture at a time never gets past the first.
type slowReader struct {
	captureReader
	arrived *sync.WaitGroup
}

func (r slowReader) Capture(ctx context.Context, key string) (domain.Intake, error) {
	r.arrived.Done()
	both := make(chan struct{})
	go func() { r.arrived.Wait(); close(both) }()
	select {
	case <-both:
	case <-time.After(5 * time.Second):
		return domain.Intake{}, errors.New("read alone")
	}
	return r.captureReader.Capture(ctx, key)
}

// Every request projects the whole bucket, and read one at a time it outlived
// Cloud Run's request timeout: the sidecars are read in parallel.
func TestTheProjectionReadsCapturesInParallel(t *testing.T) {
	var arrived sync.WaitGroup
	arrived.Add(2)
	reader := slowReader{
		captureReader: captureReader{byKind: map[domain.SourceKind][]string{domain.SourceKindSlack: {"slack/one", "slack/two"}}},
		arrived:       &arrived,
	}

	projection, err := app.NewCorpusProjector(reader).Project(context.Background())
	if err != nil {
		t.Fatalf("Project() error = %v", err)
	}
	if len(projection.Unreadable) != 0 {
		t.Errorf("unreadable = %v, want both read side by side", projection.Unreadable)
	}
}

// projections holds markdown by content hash.
type projections map[string]string

func (p projections) Projection(_ context.Context, contentHash string) (string, error) {
	return p[contentHash], nil
}

// The documents projection reads every document kind, less a local file a meeting
// cites, and carries the projection held for each.
func TestDocumentsLeaveOutWhatAMeetingCites(t *testing.T) {
	document := func(kind domain.SourceKind, key string, day int) domain.Intake {
		return domain.Intake{
			ID:         domain.IntakeID(key),
			Source:     domain.Source{Kind: kind, Locator: key},
			CapturedAt: time.Date(2026, 9, day, 12, 0, 0, 0, time.UTC),
			Artifact:   domain.CapturedArtifact{Ref: artifact.Ref{ContentHash: "sha256:" + key}},
		}
	}
	reader := captureReader{
		byKind: map[domain.SourceKind][]string{
			domain.SourceKindLink:      {"page"},
			domain.SourceKindLocalFile: {"loose", "cited"},
			domain.SourceKindSlack:     {"message"},
		},
		intakes: map[string]domain.Intake{
			"page":  document(domain.SourceKindLink, "page", 2),
			"loose": document(domain.SourceKindLocalFile, "loose", 3),
			"cited": document(domain.SourceKindLocalFile, "cited", 4),
		},
	}
	cited := func(id domain.IntakeID) bool { return id == "cited" }
	got, err := app.NewDocumentProjector(reader, projections{"sha256:page": "# Page"}, summaries{}, cited).Project(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Rows) != 2 || got.Rows[0].Key != "loose" || got.Rows[1].Key != "page" {
		t.Fatalf("rows = %+v, want loose then page", got.Rows)
	}
	if got.Rows[1].Projection != "# Page" || got.Rows[0].Projection != "" {
		t.Errorf("projections = %q, %q; want the page's alone", got.Rows[0].Projection, got.Rows[1].Projection)
	}
}

// summaries is the HeldSummaries port by key, an error for a key it maps to
// "!".
type summaries map[string]string

func (s summaries) HeldSummary(_ context.Context, capture domain.StoredCapture) (string, error) {
	if s[capture.Key] == "!" {
		return "", errors.New("unexpected end of JSON input")
	}
	return s[capture.Key], nil
}

// A document captured before its sidecar recorded a summary is shown the one
// its bytes hold; a recorded summary wins, and one that will not read says so.
func TestADocumentsSummaryIsReadFromItsBytesWhereItsSidecarHasNone(t *testing.T) {
	entry := func(key, summary string, day int) domain.Intake {
		return domain.Intake{
			ID:          domain.IntakeID(key),
			Source:      domain.Source{Kind: domain.SourceKindFeed, Locator: key},
			CapturedAt:  time.Date(2026, 9, day, 12, 0, 0, 0, time.UTC),
			Association: domain.Association{Summary: summary},
		}
	}
	reader := captureReader{
		byKind: map[domain.SourceKind][]string{domain.SourceKindFeed: {"old", "new", "broken"}},
		intakes: map[string]domain.Intake{
			"old":    entry("old", "", 1),
			"new":    entry("new", "Recorded at capture.", 2),
			"broken": entry("broken", "", 3),
		},
	}
	held := summaries{"old": "Read from the bytes.", "new": "Never asked.", "broken": "!"}
	got, err := app.NewDocumentProjector(reader, projections{}, held, func(domain.IntakeID) bool { return false }).Project(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byKey := map[string]domain.CaptureRow{}
	for _, row := range got.Rows {
		byKey[row.Key] = row
	}
	if got := byKey["old"].Intake.Association.Summary; got != "Read from the bytes." {
		t.Errorf("old summary = %q, want the bytes'", got)
	}
	if got := byKey["new"].Intake.Association.Summary; got != "Recorded at capture." {
		t.Errorf("new summary = %q, want the sidecar's", got)
	}
	if row := byKey["broken"]; row.Intake.Association.Summary != "" || row.Unread != "its summary would not read: unexpected end of JSON input" {
		t.Errorf("broken row = %q, %q; want no summary and the reason", row.Intake.Association.Summary, row.Unread)
	}
}
