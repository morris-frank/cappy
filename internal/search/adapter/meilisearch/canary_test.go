package meilisearch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/httpx"
	"github.com/morris-frank/cappy/internal/platform/provenance"
	"github.com/morris-frank/cappy/internal/search/adapter/vertex"
	searchapp "github.com/morris-frank/cappy/internal/search/app"
	"github.com/morris-frank/cappy/internal/search/domain"
)

// The canary's instance, which scripts/with-meilisearch.sh starts for
// check alone and names here. Unset, as under a bare go test, the canary
// skips; under check the script fails before go test runs if it cannot
// start one, so check never skips it.
const (
	envCanaryURL = "CAPPY_MEILISEARCH_CANARY_URL"
	envCanaryKey = "CAPPY_MEILISEARCH_CANARY_KEY"
)

// The two readers: A reads the public note, its own meeting and, until the
// roster change, the shared one; B alone reads the canary.
const (
	readerA = "a@example.com"
	readerB = "b@example.com"
)

// The canary's words, each chosen for one way a reader's answer could be
// drawn from documents beyond its filter.
var (
	// Every query word in one sentence of every canary passage, so a
	// strategy that dropped words, or matched on fewer, finds it first.
	canaryAllWords = "Rhizosphere glomalin mycorrhiza sampling, every probe word at once."
	// Words sharing the prefix of A's "rhizosphere" and sorting before it,
	// more of them than Meilisearch enumerates for a prefix, so a
	// derivation drawn from the whole dictionary would crowd A's word out.
	canaryPrefixed = prefixed("rhizos", 'a', 'o')
	// Every one-letter substitution of the typo "glomalim" A queries, which
	// A's "glomalin" is one of, so typo derivations capped over the whole
	// dictionary would crowd A's word out.
	canaryTypos = substitutions("glomalim")
)

// prefixed is every word stem+xy for x from first to last and y any letter.
func prefixed(stem string, first, last byte) []string {
	var words []string
	for x := first; x <= last; x++ {
		for y := byte('a'); y <= 'z'; y++ {
			words = append(words, stem+string([]byte{x, y}))
		}
	}
	return words
}

// substitutions is every word one letter from word by substitution.
func substitutions(word string) []string {
	var words []string
	for i := range len(word) {
		for c := byte('a'); c <= 'z'; c++ {
			if c != word[i] {
				words = append(words, word[:i]+string(c)+word[i+1:])
			}
		}
	}
	return words
}

// canaryMarkdown is the canary meeting: several passages, so distinct by
// locator has more than one of its passages to choose between, each holding
// every query word and a share of the crowding words.
func canaryMarkdown() string {
	crowd := append(append([]string{}, canaryPrefixed...), canaryTypos...)
	var b strings.Builder
	b.WriteString("# Canary sync\n\n")
	for len(crowd) > 0 {
		n := min(60, len(crowd))
		b.WriteString(canaryAllWords + " " + strings.Join(crowd[:n], " ") + ".\n\n")
		crowd = crowd[n:]
	}
	return b.String()
}

// The corpus, in the order every index is written, so a passage's internal
// id, which breaks Meilisearch's ties, is the same in the canary's index and
// its controls.
func corpus(sharedReaders ...string) []searchapp.Indexable {
	long := func(title, para string, n int) string {
		return "# " + title + "\n\n" + strings.Repeat(para+"\n\n", n)
	}
	return []searchapp.Indexable{
		{
			Document: domain.Document{
				Source: "notes", Title: "Soil health primer", Locator: "notes/soil-health.md",
				Markdown: "# Soil health primer\n\nThe rhizosphere holds glomalin, a glycoprotein of mycorrhiza.\n",
			},
			Access: searchapp.Access{Public: true},
			Facets: searchapp.Facets{Kind: "note", Date: "2026-03-02"},
		},
		{
			Document: domain.Document{
				Source: "meetings", Title: "Trial planning", Locator: "meetings/2026-05-11-trial-planning.md",
				Markdown: long("Trial planning", "Rhizosphere sampling at the second site; the glomalin assay waits on the lab.", 18),
			},
			Access: searchapp.Access{Readers: []string{readerA}},
			Facets: searchapp.Facets{Kind: "meeting", Date: "2026-05-11", Participants: []string{"Ada"}},
		},
		{
			Document: domain.Document{
				Source: "meetings", Title: "Shared review", Locator: "meetings/2026-06-20-shared-review.md",
				Markdown: long("Shared review", "Shared review of rhizosphere glomalin mycorrhiza sampling and the rhizosfere spelling.", 18),
			},
			Access: searchapp.Access{Readers: sharedReaders},
			Facets: searchapp.Facets{Kind: "meeting", Date: "2026-06-20", Participants: []string{"Ada", "Bea"}},
		},
		{
			Document: domain.Document{
				Source: "canary", Title: "Canary sync", Locator: "canary/2031-01-01-canary-sync.md",
				Markdown: canaryMarkdown(),
			},
			Access: searchapp.Access{Readers: []string{readerB}},
			Facets: searchapp.Facets{Kind: "debrief", Date: "2031-01-01", Participants: []string{"Bea", "Cyd"}},
		},
	}
}

// without is docs without the documents at locators.
func without(docs []searchapp.Indexable, locators ...string) []searchapp.Indexable {
	var kept []searchapp.Indexable
	for _, doc := range docs {
		drop := false
		for _, l := range locators {
			drop = drop || doc.Locator == l
		}
		if !drop {
			kept = append(kept, doc)
		}
	}
	return kept
}

// queryVector is the semantic query's vector: the canary's passages are
// embedded as it exactly, and the shared review's next to it, so a nearest
// neighbour search over more than the reader's passages ranks either first.
var queryVector = unit(direction("the query"))

// canaryEmbedder embeds deterministically and counts what it was asked, so
// a regrant asking it again shows.
type canaryEmbedder struct {
	mu       sync.Mutex
	passages int
}

func (e *canaryEmbedder) Embed(_ context.Context, passages []string) ([][]float32, error) {
	e.mu.Lock()
	e.passages += len(passages)
	e.mu.Unlock()
	out := make([][]float32, len(passages))
	for i, p := range passages {
		switch {
		case strings.Contains(p, canaryAllWords):
			out[i] = queryVector
		case strings.Contains(p, "Shared review"):
			v := direction(p)
			for j := range v {
				v[j] = queryVector[j] + 0.05*v[j]
			}
			out[i] = unit(v)
		default:
			out[i] = unit(direction(p))
		}
	}
	return out, nil
}

func (e *canaryEmbedder) Provenance() provenance.Block {
	return provenance.Block{Model: "canary-embedder"}
}

func (e *canaryEmbedder) asked() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.passages
}

// direction is a vector of vertex.Dimensions drawn from seed's hash.
func direction(seed string) []float32 {
	v := make([]float32, vertex.Dimensions)
	block := sha256.Sum256([]byte(seed))
	for i := range v {
		if i%8 == 0 && i > 0 {
			block = sha256.Sum256(block[:])
		}
		v[i] = float32(int32(binary.BigEndian.Uint32(block[(i%8)*4:]))) / math.MaxInt32
	}
	return v
}

func unit(v []float32) []float32 {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	norm := float32(math.Sqrt(sum))
	out := make([]float32, len(v))
	for i, x := range v {
		out[i] = x / norm
	}
	return out
}

// probe sits between the Client and the instance. It asks every read for
// more than the Client does, so what the reads never show is compared too:
// every facet's counts and stats, every attribute highlighted, the ranking
// score and its details. It records the request as the Client sent it and
// the instance's whole answer.
type probe struct {
	next http.RoundTripper
	mu   sync.Mutex
	sent map[string]any
	got  map[string]any
}

func (p *probe) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodPost || !strings.HasSuffix(req.URL.Path, "/search") {
		return p.next.RoundTrip(req)
	}
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	var sent, asked map[string]any
	if err := json.Unmarshal(body, &sent); err != nil {
		return nil, err
	}
	_ = json.Unmarshal(body, &asked)
	asked["facets"] = []string{"kind", "source", "participants", "public", "readers", "locator", "ordinal", "dateNum"}
	asked["attributesToHighlight"] = []string{"*"}
	asked["showMatchesPosition"] = true
	asked["showRankingScore"] = true
	asked["showRankingScoreDetails"] = true
	enlarged, err := json.Marshal(asked)
	if err != nil {
		return nil, err
	}
	out := req.Clone(req.Context())
	out.Body, out.ContentLength = io.NopCloser(bytes.NewReader(enlarged)), int64(len(enlarged))
	resp, err := p.next.RoundTrip(out)
	if err != nil {
		return nil, err
	}
	answer, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return nil, err
	}
	var got map[string]any
	if resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal(answer, &got); err != nil {
			return nil, err
		}
		// The time it took and the request's own id are the fields no
		// corpus decides.
		delete(got, "processingTimeMs")
		delete(got, "requestUid")
	}
	p.mu.Lock()
	p.sent, p.got = sent, got
	p.mu.Unlock()
	resp.Body = io.NopCloser(bytes.NewReader(answer))
	return resp, nil
}

// last is the request the Client last sent and the whole answer to it.
func (p *probe) last() (sent, got map[string]any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sent, p.got
}

// answer is one read's hits as the Client decoded them, and the whole
// answer the probe saw beside them.
type answer struct {
	Hits []Hit
	Full map[string]any
}

// canaryReads are what the canary asks each index as a reader: text
// searches whose words a leak would have to cross, a listing, and semantic
// top-k.
var canaryReads = []struct {
	name string
	read func(ctx context.Context, c *Client, reader string) ([]Hit, error)
}{
	{"search every word", func(ctx context.Context, c *Client, r string) ([]Hit, error) {
		return c.Search(ctx, r, "rhizosphere glomalin mycorrhiza", InAll, 20)
	}},
	{"search a prefix", func(ctx context.Context, c *Client, r string) ([]Hit, error) {
		return c.Search(ctx, r, "rhizos", InAll, 20)
	}},
	{"search a one-letter typo", func(ctx context.Context, c *Client, r string) ([]Hit, error) {
		return c.Search(ctx, r, "glomalim", InAll, 20)
	}},
	{"search a two-letter typo", func(ctx context.Context, c *Client, r string) ([]Hit, error) {
		return c.Search(ctx, r, "rhizosfere", InAll, 20)
	}},
	{"search a word only the canary holds", func(ctx context.Context, c *Client, r string) ([]Hit, error) {
		return c.Search(ctx, r, "glomalam", InAll, 20)
	}},
	{"list", func(ctx context.Context, c *Client, r string) ([]Hit, error) { return c.List(ctx, r) }},
	{"hybrid top 3", func(ctx context.Context, c *Client, r string) ([]Hit, error) {
		return c.Hybrid(ctx, r, "rhizosphere glomalin", queryVector, Within{}, 3)
	}},
	{"hybrid top 50", func(ctx context.Context, c *Client, r string) ([]Hit, error) {
		return c.Hybrid(ctx, r, "rhizosphere glomalin", queryVector, Within{}, 50)
	}},
}

// TestCanaryMeetingLeavesAnotherReadersAnswersUnchanged is the canary: a
// meeting only B may read leaves every answer A is given, whole, identical
// to the answer from a corpus without it, before and after a roster change
// revoking A from a shared meeting reaches the index by the sync's partial
// update. It runs against a real Meilisearch at mise.toml's version, through
// the Client's own reads and the pass's own Sync, so the filter, the
// matching strategy and the index's settings are proved where they act.
func TestCanaryMeetingLeavesAnotherReadersAnswersUnchanged(t *testing.T) {
	url, key := os.Getenv(envCanaryURL), os.Getenv(envCanaryKey)
	if url == "" {
		t.Skip("$" + envCanaryURL + " is unset: the canary runs under mise run check, which starts its Meilisearch")
	}
	ctx := t.Context()
	p := &probe{next: &http.Transport{}}
	index := func(uid string) *Client {
		c := New(url, key, WithPollInterval(10*time.Millisecond), WithHTTPClient(httpx.New(httpx.WithTransport(p))))
		c.index = uid
		if err := c.EnsureIndex(ctx); err != nil {
			t.Fatalf("EnsureIndex %s: %v", uid, err)
		}
		return c
	}
	embedder := &canaryEmbedder{}
	write := func(c *Client, docs []searchapp.Indexable) searchapp.Synced {
		t.Helper()
		synced, err := searchapp.NewSemanticIndex(NewVectors(c), embedder).Within(PassageLimit).Sync(ctx, docs)
		if err != nil {
			t.Fatalf("Sync %s: %v", c.index, err)
		}
		return synced
	}
	ask := func(c *Client, reader string, read func(context.Context, *Client, string) ([]Hit, error)) answer {
		t.Helper()
		hits, err := read(ctx, c, reader)
		if err != nil {
			t.Fatalf("read %s as %s: %v", c.index, reader, err)
		}
		sent, got := p.last()
		if sent["filter"] != Readable(reader) {
			t.Fatalf("a read of %s as %s sent filter %v, want %q", c.index, reader, sent["filter"], Readable(reader))
		}
		if q, ok := sent["q"].(string); ok && q != "" && sent["matchingStrategy"] != "all" {
			t.Fatalf("a text read of %s sent matchingStrategy %v, want all", c.index, sent["matchingStrategy"])
		}
		return answer{Hits: hits, Full: got}
	}
	same := func(phase string, canary, control *Client) {
		t.Helper()
		for _, r := range canaryReads {
			got, want := ask(canary, readerA, r.read), ask(control, readerA, r.read)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("%s, %s: A's answer with the canary differs from without it\nwith:    %s\nwithout: %s", phase, r.name, show(got), show(want))
			}
		}
	}

	shared := []string{readerA, readerB}
	canary, control := index("canary"), index("canary_control")
	if got := write(canary, corpus(shared...)); got.Embedded != 4 {
		t.Fatalf("the canary index's first Sync = %+v, want 4 embedded", got)
	}
	write(control, without(corpus(shared...), "canary/2031-01-01-canary-sync.md"))

	// The canary must be findable, or its absence from A's answers proves
	// nothing: B is given it by every word chosen to cross a filter.
	for _, r := range canaryReads {
		if b := ask(canary, readerB, r.read); !holds(b.Hits, "canary/2031-01-01-canary-sync.md") {
			t.Fatalf("%s: B is not given the canary, so the canary proves nothing: %s", r.name, show(b))
		}
	}
	same("before the roster change", canary, control)

	sharedBefore := ask(canary, readerB, canaryReads[len(canaryReads)-1].read)
	asked := embedder.asked()
	if got := write(canary, corpus(readerB)); got != (searchapp.Synced{Unchanged: 3, Regranted: 1}) {
		t.Fatalf("the roster change's Sync = %+v, want 3 unchanged and 1 regranted", got)
	}
	if embedder.asked() != asked {
		t.Fatalf("the roster change embedded %d passages, want none: a regrant is a partial update", embedder.asked()-asked)
	}
	// B's semantic hits, scores included, are unchanged by A's revocation,
	// so the partial update kept every vector the shared review was
	// embedded with; only the readers facet moves.
	if after := ask(canary, readerB, canaryReads[len(canaryReads)-1].read); !reflect.DeepEqual(after.Hits, sharedBefore.Hits) || !holds(after.Hits, "meetings/2026-06-20-shared-review.md") {
		t.Fatalf("B's semantic answer changed with A's revocation, so the regrant lost a vector\nbefore: %s\nafter:  %s", show(sharedBefore), show(after))
	}
	revoked := index("canary_revoked")
	write(revoked, without(corpus(readerB), "canary/2031-01-01-canary-sync.md", "meetings/2026-06-20-shared-review.md"))
	same("after the roster change", canary, revoked)
}

func holds(hits []Hit, locator string) bool {
	for _, h := range hits {
		if h.Locator == locator {
			return true
		}
	}
	return false
}

func show(a answer) string {
	data, _ := json.Marshal(a.Full)
	return string(data)
}
