package zotero_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/zotero"
	"github.com/morris-frank/cappy/internal/intake/domain"
)

const group = "6463098"

// PDF is what the fake storage serves: a stand-in for a paper's bytes.
const PDF = "%PDF-1.4\n% stand-in\n"

// library serves the real responses under testdata/zotero the way Zotero
// answered them, and records every request so a test can ask what was sent.
type library struct {
	t        *testing.T
	mu       sync.Mutex
	requests []*http.Request
	// edited is the library after items.since-2152.json: the child note
	// edited and a new annotation on the PDF.
	edited bool
}

func (l *library) serve(w http.ResponseWriter, r *http.Request) {
	l.mu.Lock()
	l.requests = append(l.requests, r.Clone(context.Background()))
	l.mu.Unlock()
	if r.Method != http.MethodGet {
		l.t.Errorf("%s %s: the capture sent a request that is not a GET", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	query := r.URL.Query()
	switch {
	case strings.HasPrefix(r.URL.Path, "/storage/"):
		_, _ = io.WriteString(w, PDF)
	case r.URL.Path == "/groups/"+group+"/items/FULBD8YN/file",
		r.URL.Path == "/groups/"+group+"/items/DIN5UGV5/file":
		w.Header().Set("Location", "http://"+r.Host+"/storage/dc72136c?X-Amz-Signature=presigned")
		w.WriteHeader(http.StatusFound)
	case strings.HasSuffix(r.URL.Path, "/file"):
		w.WriteHeader(http.StatusNotFound)
	case r.URL.Path == "/groups/"+group+"/collections":
		l.fixture(w, "collections.json", 1)
	case strings.HasSuffix(r.URL.Path, "/children"):
		l.children(w, strings.Split(r.URL.Path, "/")[4])
	case r.URL.Path == "/groups/"+group+"/items/top" && query.Get("format") == "keys":
		if query.Get("start") == "0" {
			_, _ = w.Write(l.read("items.top.keys"))
		}
	case r.URL.Path != "/groups/"+group+"/items":
		w.WriteHeader(http.StatusNotFound)
	case r.Header.Get("If-Modified-Since-Version") == "2152" && !l.edited:
		w.Header().Set("Last-Modified-Version", "2152")
		w.WriteHeader(http.StatusNotModified)
	case query.Get("since") == "2152" && l.edited:
		l.fixture(w, "items.since-2152.json", 2)
	case query.Get("since") == "" && query.Get("itemKey") == "":
		l.answer(w, l.items(l.listings()...))
	case query.Get("since") == "2140":
		l.fixture(w, "items.since-2140.json", 6)
	case query.Get("since") == "2160":
		l.fixture(w, "items.since-2160.json", 2)
	case query.Get("itemKey") != "":
		l.byKey(w, strings.Split(query.Get("itemKey"), ","))
	default:
		w.WriteHeader(http.StatusBadRequest)
	}
}

func (l *library) read(name string) []byte {
	body, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "testdata", "zotero", name))
	if err != nil {
		l.t.Fatal(err)
	}
	return body
}

// listings are the fixtures the library holds in its current state.
func (l *library) listings() []string {
	names := []string{"items.since-2140.json", "items.since-2160.json", "items.itemKey-8SYZHBBC.json", "items.itemKey-GGKQBGRD.json"}
	if l.edited {
		names = append(names, "items.since-2152.json")
	}
	return names
}

// heldItem is one item of a listing fixture, as Zotero sent it.
type heldItem struct {
	key, parent string
	version     int
	raw         json.RawMessage
}

// items is every item the named fixtures hold, each at its highest version,
// in the order first met.
func (l *library) items(names ...string) []heldItem {
	var out []heldItem
	at := map[string]int{}
	for _, name := range names {
		var items []json.RawMessage
		if err := json.Unmarshal(l.read(name), &items); err != nil {
			l.t.Fatal(err)
		}
		for _, raw := range items {
			var it struct {
				Key     string
				Version int
				Data    struct{ ParentItem string }
			}
			_ = json.Unmarshal(raw, &it)
			held := heldItem{key: it.Key, parent: it.Data.ParentItem, version: it.Version, raw: raw}
			switch i, ok := at[it.Key]; {
			case !ok:
				at[it.Key] = len(out)
				out = append(out, held)
			case it.Version > out[i].version:
				out[i] = held
			}
		}
	}
	return out
}

// byKey answers an itemKey filter from every listing fixture, as Zotero
// would: the items it holds under those keys, and silence for the rest.
func (l *library) byKey(w http.ResponseWriter, keys []string) {
	var found []heldItem
	for _, it := range l.items(l.listings()...) {
		if slices.Contains(keys, it.key) {
			found = append(found, it)
		}
	}
	l.answer(w, found)
}

// children answers an item's children as Zotero would: every item whose
// parentItem it is, notes and attachments of an item, annotations of an
// attachment.
func (l *library) children(w http.ResponseWriter, key string) {
	var found []heldItem
	for _, it := range l.items(l.listings()...) {
		if it.parent == key {
			found = append(found, it)
		}
	}
	l.answer(w, found)
}

func (l *library) answer(w http.ResponseWriter, items []heldItem) {
	raws := make([][]byte, len(items))
	for i, it := range items {
		raws[i] = it.raw
	}
	// Joined by hand: json.Marshal would compact what Zotero sent.
	body := append(append([]byte("["), bytes.Join(raws, []byte(","))...), ']')
	w.Header().Set("Last-Modified-Version", "2152")
	w.Header().Set("Total-Results", strconv.Itoa(len(items)))
	_, _ = w.Write(body)
}

func (l *library) fixture(w http.ResponseWriter, name string, total int) {
	body := l.read(name)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Last-Modified-Version", "2152")
	w.Header().Set("Total-Results", strconv.Itoa(total))
	_, _ = w.Write(body)
}

// collect is a pass that keeps every item it is handed.
func collect(connector *zotero.Connector, since int) (zotero.Sweep, []zotero.Checkpointed, error) {
	var items []zotero.Checkpointed
	sweep, err := connector.Collect(context.Background(), since, func(_ context.Context, it zotero.Checkpointed) error {
		items = append(items, it)
		return nil
	})
	return sweep, items, err
}

func newLibrary(t *testing.T) (*library, *zotero.Connector) {
	t.Helper()
	lib := &library{t: t}
	server := httptest.NewServer(http.HandlerFunc(lib.serve))
	t.Cleanup(server.Close)
	client := zotero.NewClient("secret-key", group, zotero.WithBaseURL(server.URL))
	return lib, zotero.New(client, group)
}

// A sweep since a version finds the changed items and brings in the parent
// of an attachment whose own version did not move, and the version it
// reports is the library's.
func TestCollectFindsChangedItemsAndTheParentsOfChangedAttachments(t *testing.T) {
	_, connector := newLibrary(t)
	sweep, items, err := collect(connector, 2140)
	if err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if sweep.Version != 2152 || sweep.Changed != 6 {
		t.Errorf("Version, Changed = %d, %d, want 2152, 6", sweep.Version, sweep.Changed)
	}
	var got []string
	for _, item := range items {
		got = append(got, item.Key+"<"+item.Attachment.Key)
	}
	if want := "8SYZHBBC<FULBD8YN R9J7ZAYD<FLUQWZEX A27R4LX3<DIN5UGV5"; strings.Join(got, " ") != want {
		t.Errorf("items = %v, want %s: each citable item with its best attachment", got, want)
	}
	gtdb := items[0]
	if gtdb.Locator != "zotero/groups/6463098/items/8SYZHBBC" || gtdb.Attachment.MediaType != "application/pdf" || gtdb.Attachment.Name != "FULBD8YN.pdf" {
		t.Errorf("item = %+v, want the item under its group, its PDF named by key", gtdb)
	}
	if !strings.Contains(string(gtdb.Association.Citation), `"DOI": "10.1093/nar/gkaf1040"`) {
		t.Errorf("Citation = %s, want Zotero's CSL-JSON as it answered", gtdb.Association.Citation)
	}
	if gtdb.Association.SourceURL != "https://www.zotero.org/groups/6463098/items/8SYZHBBC" {
		t.Errorf("SourceURL = %q, want the item's page", gtdb.Association.SourceURL)
	}
	if want := time.Date(2026, 9, 23, 2, 18, 31, 0, time.UTC); !gtdb.Association.AddedAt.Equal(want) {
		t.Errorf("AddedAt = %v, want the item's dateAdded %v, which its CSL-JSON does not carry", gtdb.Association.AddedAt, want)
	}
}

// Nothing the capture does writes to Zotero: a whole pass, every file
// included, is GETs and nothing else.
func TestTheCaptureSendsNothingButGET(t *testing.T) {
	lib, connector := newLibrary(t)
	_, items, err := collect(connector, 2140)
	if err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	for _, item := range items {
		if body, err := connector.Open(context.Background(), item.Item); err == nil {
			_ = body.Close()
		}
	}
	for _, r := range lib.requests {
		if r.Method != http.MethodGet {
			t.Errorf("%s %s, want GET alone", r.Method, r.URL)
		}
	}
	if len(lib.requests) < 5 {
		t.Errorf("%d requests, want the listing, the parent and the files", len(lib.requests))
	}
}

func TestAnUnchangedLibraryIsOneNotModified(t *testing.T) {
	lib, connector := newLibrary(t)
	sweep, items, err := collect(connector, 2152)
	if err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if len(items) != 0 || sweep.Found != 0 || sweep.Version != 2152 || len(lib.requests) != 1 {
		t.Errorf("sweep = %+v after %d requests, want nothing, the same version, one request", sweep, len(lib.requests))
	}
}

// The file is followed to storage by hand, and the API key goes to Zotero
// and never to the host a presigned URL names.
func TestOpenFollowsTheStorageRedirectWithoutTheKey(t *testing.T) {
	lib, connector := newLibrary(t)
	_, items, err := collect(connector, 2140)
	if err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	body, err := connector.Open(context.Background(), items[0].Item)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	got, _ := io.ReadAll(body)
	_ = body.Close()
	if string(got) != PDF {
		t.Errorf("Open() = %q, want the stored file", got)
	}
	for _, r := range lib.requests {
		keyed := r.Header.Get("Zotero-API-Key") != ""
		if storage := strings.HasPrefix(r.URL.Path, "/storage/"); storage == keyed {
			t.Errorf("%s: Zotero-API-Key sent = %t, want the key on Zotero's requests alone", r.URL.Path, keyed)
		}
	}
}

func TestOpenSaysWhenZoteroHoldsNoFile(t *testing.T) {
	_, connector := newLibrary(t)
	_, items, err := collect(connector, 2140)
	if err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if _, err := connector.Open(context.Background(), items[1].Item); !errors.Is(err, zotero.ErrNoFile) {
		t.Errorf("Open() error = %v, want ErrNoFile", err)
	}
}

// A pass hands its items on oldest change first, each with the watermark
// that keeping it and those before it earns, so a pass cut short keeps its
// place: GTDB's attachments changed at 2141 and 2142, Hunt's preprint at 2145,
// and the benchmark at 2149, the library at 2152.
func TestCollectHandsItemsOnOldestChangeFirstEachWithItsWatermark(t *testing.T) {
	_, connector := newLibrary(t)
	sweep, items, err := collect(connector, 2140)
	if err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var got []string
	for _, it := range items {
		got = append(got, fmt.Sprintf("%s@%d", it.Key, it.Through))
	}
	if want := "8SYZHBBC@2144 R9J7ZAYD@2148 A27R4LX3@2152"; strings.Join(got, " ") != want || sweep.Found != 3 {
		t.Errorf("items = %v, Found = %d, want %s, 3", got, sweep.Found, want)
	}
}

// What keep refuses ends the pass there, the error its own and no item handed
// on after it.
func TestCollectStopsAtTheItemKeepRefuses(t *testing.T) {
	_, connector := newLibrary(t)
	refused := errors.New("custody refused")
	var kept []string
	_, err := connector.Collect(context.Background(), 2140, func(_ context.Context, it zotero.Checkpointed) error {
		if it.Key == "R9J7ZAYD" {
			return refused
		}
		kept = append(kept, it.Key)
		return nil
	})
	if !errors.Is(err, refused) || !slices.Equal(kept, []string{"8SYZHBBC"}) {
		t.Errorf("Collect() = %v after keeping %v, want keep's error after 8SYZHBBC alone", err, kept)
	}
}

// An annotation or a child note is part of an item, never an item of its
// own: the listing's annotation on a PDF, as Zotero answered NAEYR9J3, and a
// note on a paper bring in the paper they belong to, the annotation through
// the attachment it was made on, and nothing of either is an item itself.
func TestCollectFoldsAChangedNoteOrAnnotationIntoItsItem(t *testing.T) {
	lib, connector := newLibrary(t)
	sweep, items, err := collect(connector, 2160)
	if err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if sweep.Changed != 2 || len(items) != 1 || items[0].Key != "8SYZHBBC" {
		t.Fatalf("Changed, Items = %d, %+v, want 2 changed and the paper they belong to", sweep.Changed, items)
	}
	meta := items[0].Association.Zotero
	if meta == nil || len(meta.Notes) != 1 || meta.Notes[0].HTML != "<p>Reading notes</p>" {
		t.Fatalf("Zotero = %+v, want the paper's child note", meta)
	}
	if meta.Version != 2159 {
		t.Errorf("Version = %d, want 2159: the note's, above the paper's own 2138", meta.Version)
	}
	for _, r := range lib.requests {
		if strings.HasSuffix(r.URL.Path, "/file") {
			t.Errorf("%s: collecting downloads no file", r.URL.Path)
		}
	}
}

// An item's metadata is its data's fields CSL-JSON lacks or names otherwise,
// its child notes, and each attachment with its annotations under it in
// Zotero's reading order; the best attachment carries the MD5 Zotero states.
func TestCollectReadsTheItemsMetadata(t *testing.T) {
	lib, connector := newLibrary(t)
	lib.edited = true
	_, items, err := collect(connector, 2152)
	if err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("Items = %+v, want the paper alone", items)
	}
	gtdb := items[0]
	if gtdb.Attachment.Key != "FULBD8YN" || gtdb.Attachment.MD5 != "b569d6430a11d8c430d0aea959492b4f" {
		t.Errorf("Attachment = %+v, want the PDF with Zotero's MD5", gtdb.Attachment)
	}
	meta := gtdb.Association.Zotero
	if meta.Version != 2172 || meta.BestAttachment != "FULBD8YN" || meta.ItemType != "journalArticle" || meta.PublicationTitle != "Nucleic Acids Research" ||
		meta.DOI != "10.1093/nar/gkaf1040" || meta.URL != "https://doi.org/10.1093/nar/gkaf1040" || meta.Date != "2026-01-06" ||
		!strings.HasPrefix(meta.AbstractNote, "The Genome Taxonomy Database") || len(meta.Creators) != 6 ||
		meta.Creators[0] != (domain.ZoteroCreator{CreatorType: "author", FirstName: "Donovan H", LastName: "Parks"}) ||
		!meta.DateModified.Equal(time.Date(2026, 9, 23, 2, 18, 31, 0, time.UTC)) {
		t.Errorf("Zotero = %+v", meta)
	}
	if len(meta.Notes) != 1 || !strings.Contains(meta.Notes[0].HTML, "<strong>715 230</strong>") {
		t.Errorf("Notes = %+v, want the edited note", meta.Notes)
	}
	var keys []string
	for _, a := range meta.Attachments {
		keys = append(keys, a.Key)
	}
	if strings.Join(keys, " ") != "FULBD8YN AQNPYVSI" {
		t.Fatalf("Attachments = %v, want the PDF and the snapshot, oldest first", keys)
	}
	pdf := meta.Attachments[0]
	if pdf.MD5 != "b569d6430a11d8c430d0aea959492b4f" || pdf.ContentType != "application/pdf" || pdf.Title != "Full Text PDF" || len(pdf.Annotations) != 2 {
		t.Fatalf("PDF = %+v", pdf)
	}
	if want := (domain.ZoteroAnnotation{
		Key: "Q8M2XK4T", Type: "underline", Text: "species clusters", Comment: "compare with R9", Color: "#2ea8e5", PageLabel: "4",
		DateModified: time.Date(2026, 10, 30, 9, 14, 2, 0, time.UTC),
	}); pdf.Annotations[0].Key != "NAEYR9J3" || pdf.Annotations[1] != want {
		t.Errorf("Annotations = %+v, want the highlight on page 3, then %+v", pdf.Annotations, want)
	}
}

// A full pass reads every item's children out of the listing it already
// holds, asking no item for its children, and names collections as the
// library names them.
func TestAFullCollectNamesCollectionsAndAsksForNoChildren(t *testing.T) {
	lib, connector := newLibrary(t)
	_, items, err := collect(connector, 0)
	if err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	byKey := map[string]zotero.Checkpointed{}
	for _, it := range items {
		byKey[it.Key] = it
	}
	software := byKey["GGKQBGRD"].Association.Zotero
	if software == nil || len(software.Collections) != 1 || software.Collections[0] != "L6 water holding capacity" ||
		len(software.Tags) != 1 || software.Tags[0] != (domain.ZoteroTag{Tag: "L6-water-holding-capacity"}) {
		t.Errorf("GGKQBGRD = %+v, want its collection by name and its tag", software)
	}
	gtdb := byKey["8SYZHBBC"].Association.Zotero
	if gtdb == nil || len(gtdb.Notes) != 1 || len(gtdb.Attachments) != 2 || len(gtdb.Attachments[0].Annotations) != 1 {
		t.Errorf("8SYZHBBC = %+v, want its note and its PDF's annotation from the listing", gtdb)
	}
	for _, r := range lib.requests {
		if strings.HasSuffix(r.URL.Path, "/children") {
			t.Errorf("%s: a full listing already holds every child", r.URL.Path)
		}
	}
}

func TestTopLevelIsZoterosItemsTop(t *testing.T) {
	lib, connector := newLibrary(t)
	keys, err := connector.TopLevel(context.Background())
	if err != nil {
		t.Fatalf("TopLevel() error = %v", err)
	}
	if want := "A27R4LX3 R9J7ZAYD 8SYZHBBC GGKQBGRD"; strings.Join(keys, " ") != want {
		t.Errorf("TopLevel() = %v, want %s", keys, want)
	}
	if path := lib.requests[0].URL.Path; path != "/groups/"+group+"/items/top" {
		t.Errorf("asked %s, want items/top", path)
	}
}

// A key listing Zotero pages is read to its end, and one it answers whole in
// a single response is not asked again past it.
func TestTopKeysReadsEveryPage(t *testing.T) {
	var all []string
	for i := range 150 {
		all = append(all, fmt.Sprintf("K%07d", i))
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start, _ := strconv.Atoi(r.URL.Query().Get("start"))
		end := min(start+100, len(all))
		_, _ = io.WriteString(w, strings.Join(all[min(start, end):end], "\n")+"\n")
	}))
	t.Cleanup(server.Close)
	keys, err := zotero.NewClient("secret-key", group, zotero.WithBaseURL(server.URL)).TopKeys(context.Background())
	if err != nil {
		t.Fatalf("TopKeys() error = %v", err)
	}
	if !slices.Equal(keys, all) {
		t.Errorf("TopKeys() = %d keys, want all %d", len(keys), len(all))
	}
}

// Only what Zotero itself calls an annotation is one: a paper is not, and a
// key the library no longer holds is not either.
func TestAnnotationsAreWhatZoteroSaysAreAnnotations(t *testing.T) {
	_, connector := newLibrary(t)
	got, err := connector.Annotations(context.Background(), []string{"NAEYR9J3", "8SYZHBBC", "K3W7QZ2D", "DELETED1"})
	if err != nil {
		t.Fatalf("Annotations() error = %v", err)
	}
	if !slices.Equal(got, []string{"NAEYR9J3"}) {
		t.Errorf("Annotations() = %v, want NAEYR9J3 alone", got)
	}
}

func TestKeyOfReadsOnlyThisGroupsLocators(t *testing.T) {
	_, connector := newLibrary(t)
	for locator, want := range map[string]string{
		"zotero/groups/" + group + "/items/NAEYR9J3": "NAEYR9J3",
		"zotero/groups/1/items/NAEYR9J3":             "",
		"zotero/groups/" + group + "/items/":         "",
		"zotero/groups/" + group + "/items/A/B":      "",
	} {
		if got, ok := connector.KeyOf(locator); got != want || ok != (want != "") {
			t.Errorf("KeyOf(%q) = %q, %t, want %q", locator, got, ok, want)
		}
	}
}

// listing is an API holding one changed listing and nothing else, so a test
// states the items a pass sorts.
type listing struct{ items []string }

func (l listing) Items(context.Context, int, int) (zotero.Page, error) {
	page := zotero.Page{Total: len(l.items), Version: 7}
	for _, raw := range l.items {
		page.Items = append(page.Items, json.RawMessage(raw))
	}
	return page, nil
}

func (listing) ItemsByKey(context.Context, []string) (zotero.Page, error) {
	return zotero.Page{}, nil
}

func (listing) Children(context.Context, string, int) (zotero.Page, error) {
	return zotero.Page{}, nil
}

func (listing) Collections(context.Context, int) (zotero.Page, error) {
	return zotero.Page{}, nil
}

func (listing) File(context.Context, string) (io.ReadCloser, error) { return nil, zotero.ErrNoFile }

func (listing) TopKeys(context.Context) ([]string, error) { return nil, nil }

// A standalone attachment is an item only with a stored file, a standalone
// note never is, and an annotation on a listed attachment brings in that
// attachment's item once, however often it is named.
func TestCollectSortsStandaloneChildrenAndListedAttachments(t *testing.T) {
	api := listing{items: []string{
		`{"key":"FILE0001","data":{"itemType":"attachment"},"links":{"enclosure":{"type":"application/pdf"}}}`,
		`{"key":"NAME0001","data":{"itemType":"attachment"}}`,
		`{"key":"NOTE0001","data":{"itemType":"note"}}`,
		`{"key":"PAPR0001","data":{"itemType":"journalArticle"}}`,
		`{"key":"PDF00001","data":{"itemType":"attachment","parentItem":"PAPR0001"}}`,
		`{"key":"ANNO0001","data":{"itemType":"annotation","parentItem":"PDF00001"}}`,
	}}
	sweep, items, err := collect(zotero.New(api, group), 5)
	if err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var got []string
	for _, it := range items {
		got = append(got, it.Key+"<"+it.Attachment.Key)
	}
	if want := "FILE0001<FILE0001 PAPR0001<"; strings.Join(got, " ") != want || sweep.Changed != 6 || sweep.Version != 7 {
		t.Errorf("items, Changed, Version = %v, %d, %d, want %s, 6, 7", got, sweep.Changed, sweep.Version, want)
	}
}

// zoteroChildren is a listing that answers children by parentItem and, as
// Zotero does, refuses them (HTTP 400) on any attachment but a PDF, EPUB or
// snapshot.
type zoteroChildren struct{ listing }

func (l zoteroChildren) Children(_ context.Context, key string, _ int) (zotero.Page, error) {
	var page zotero.Page
	for _, raw := range l.items {
		var it struct {
			Key  string
			Data struct{ ItemType, ParentItem, ContentType, LinkMode string }
		}
		_ = json.Unmarshal([]byte(raw), &it)
		if it.Key == key && it.Data.ItemType == "attachment" &&
			(it.Data.LinkMode == "linked_url" || !slices.Contains([]string{"application/pdf", "application/epub+zip", "text/html"}, it.Data.ContentType)) {
			return zotero.Page{}, &zotero.Error{StatusCode: http.StatusBadRequest, URL: key + "/children"}
		}
		if it.Data.ParentItem == key {
			page.Items = append(page.Items, json.RawMessage(raw))
		}
	}
	page.Total = len(page.Items)
	return page, nil
}

// An image or a linked URL under a paper is read with no annotations: Zotero
// refuses children on anything but a PDF, EPUB or snapshot.
func TestCollectAsksNoChildrenOfAnAttachmentZoteroCannotAnnotate(t *testing.T) {
	api := zoteroChildren{listing{items: []string{
		`{"key":"PAPR0001","data":{"itemType":"journalArticle"}}`,
		`{"key":"JPEG0001","data":{"itemType":"attachment","parentItem":"PAPR0001","linkMode":"imported_file","contentType":"image/jpeg"}}`,
		`{"key":"LINK0001","data":{"itemType":"attachment","parentItem":"PAPR0001","linkMode":"linked_url","contentType":"text/html"}}`,
		`{"key":"PDF00001","data":{"itemType":"attachment","parentItem":"PAPR0001","linkMode":"imported_url","contentType":"application/pdf"}}`,
	}}}
	_, items, err := collect(zotero.New(api, group), 5)
	if err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if len(items) != 1 || len(items[0].Association.Zotero.Attachments) != 3 {
		t.Errorf("Items = %+v, want the paper with its three attachments", items)
	}
}

// overlapping is a library of papers whose children Zotero answers slowly,
// counting how many are asked at once.
type overlapping struct {
	listing
	mu             sync.Mutex
	inFlight, most int
}

func (o *overlapping) Children(context.Context, string, int) (zotero.Page, error) {
	o.mu.Lock()
	o.inFlight++
	o.most = max(o.most, o.inFlight)
	o.mu.Unlock()
	time.Sleep(20 * time.Millisecond)
	o.mu.Lock()
	o.inFlight--
	o.mu.Unlock()
	return zotero.Page{}, nil
}

// An item's children are read a few items ahead of keep, never more than
// four at once, and the items still reach keep in order: a bulk import read
// one item's children at a time took ~2.4 s an item.
func TestCollectReadsChildrenAFewItemsAhead(t *testing.T) {
	api := &overlapping{}
	var want []string
	for i := range 12 {
		key := fmt.Sprintf("PAPR%04d", i)
		want = append(want, key)
		api.items = append(api.items, fmt.Sprintf(`{"key":%q,"version":%d,"data":{"itemType":"journalArticle"}}`, key, 10+i))
	}
	_, items, err := collect(zotero.New(api, group), 5)
	if err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var got []string
	for _, it := range items {
		got = append(got, it.Key)
	}
	if !slices.Equal(got, want) {
		t.Errorf("items = %v, want them in order %v", got, want)
	}
	if api.most < 2 || api.most > 4 {
		t.Errorf("at most %d items' children asked at once, want 2 to 4", api.most)
	}
}

// A Backoff Zotero sends holds the next request for the seconds it asks.
func TestABackoffHoldsTheNextRequest(t *testing.T) {
	var mu sync.Mutex
	var at []time.Time
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		at = append(at, time.Now())
		first := len(at) == 1
		mu.Unlock()
		if first {
			w.Header().Set("Backoff", "1")
		}
		w.Header().Set("Total-Results", "0")
		_, _ = io.WriteString(w, "[]")
	}))
	t.Cleanup(server.Close)
	client := zotero.NewClient("secret-key", group, zotero.WithBaseURL(server.URL))
	for range 2 {
		if _, err := client.Children(context.Background(), "PAPR0001", 0); err != nil {
			t.Fatalf("Children() error = %v", err)
		}
	}
	if held := at[1].Sub(at[0]); held < time.Second {
		t.Errorf("second request %v after the first, want the Backoff's second", held)
	}
}
