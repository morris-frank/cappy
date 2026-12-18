// Package gcstest serves one bucket over the part of the GCS JSON API cappy
// uses, so a test can exercise the hosted path with no credentials and no
// network.
//
// It is hand-written rather than fsouza/fake-gcs-server because that emulator
// costs 228 modules — grpc, protobuf, the real storage client — in a repository
// whose entire dependency set is smaller than that, to cover five endpoints.
// What it has to get right is the precondition behaviour, which is the whole of
// what the store depends on.
//
// It is a package rather than a fixture inside one test because two suites need
// the same bucket: the store's own tests, and the command's hosted acceptance
// run. Two fixtures would be two descriptions of one API, and the second one to
// drift would be the one nobody noticed.
//
// What it does not prove: that Google behaves this way. A fixture can reproduce
// a service's bug faithfully by accident — cappy's own Graph adapter shipped a
// $filter the fixture tenant ignored exactly as the real one does, and the
// fixture agreed with the bug for months. Only a run against a real bucket
// settles that.
package gcstest

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/objectstore"
)

// Bucket is a running fixture bucket. The zero value is not usable; call
// NewBucket.
type Bucket struct {
	*httptest.Server

	name string

	mu      sync.Mutex
	objects map[string]storedObject
	next    int64
	seen    []string
	reads   map[string]int
}

type storedObject struct {
	data       []byte
	generation int64
}

// NewBucket starts a bucket called name and stops it when the test ends.
func NewBucket(t *testing.T, name string) *Bucket {
	t.Helper()

	b := &Bucket{name: name, objects: make(map[string]storedObject), reads: map[string]int{}}
	b.Server = httptest.NewServer(http.HandlerFunc(b.serve))
	t.Cleanup(b.Close)
	return b
}

func (b *Bucket) serve(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	b.seen = append(b.seen, r.Header.Get("Authorization"))
	b.mu.Unlock()

	switch {
	case strings.HasPrefix(r.URL.Path, "/upload/storage/v1/b/"+b.name+"/o"):
		b.upload(w, r)
	case strings.HasPrefix(r.URL.Path, "/storage/v1/b/"+b.name+"/o/") && r.Method == http.MethodDelete:
		b.delete(w, r)
	case strings.HasPrefix(r.URL.Path, "/storage/v1/b/"+b.name+"/o/"):
		b.download(w, r)
	case r.URL.Path == "/storage/v1/b/"+b.name+"/o":
		b.list(w, r)
	default:
		b.fail(w, http.StatusNotFound, "no such route")
	}
}

func (b *Bucket) upload(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	data, err := io.ReadAll(r.Body)
	if err != nil {
		b.fail(w, http.StatusBadRequest, "unreadable body")
		return
	}

	precondition, stated := r.URL.Query()["ifGenerationMatch"]
	if !stated {
		// Every write cappy makes is conditional. An unconditional one is a bug
		// worth failing loudly rather than accepting.
		b.fail(w, http.StatusBadRequest, "ifGenerationMatch is required")
		return
	}
	want, err := strconv.ParseInt(precondition[0], 10, 64)
	if err != nil {
		b.fail(w, http.StatusBadRequest, "unparseable ifGenerationMatch")
		return
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	// GCS treats an absent object as generation zero, which is why create is
	// spelled ifGenerationMatch=0 and why a replace of something absent is a
	// precondition failure rather than a 404.
	current := int64(0)
	if existing, ok := b.objects[name]; ok {
		current = existing.generation
	}
	if current != want {
		b.fail(w, http.StatusPreconditionFailed, "generation mismatch")
		return
	}

	b.next++
	b.objects[name] = storedObject{data: data, generation: b.next}

	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"name":"`+name+`","generation":"`+strconv.FormatInt(b.next, 10)+`"}`)
}

func (b *Bucket) download(w http.ResponseWriter, r *http.Request) {
	prefix := "/storage/v1/b/" + b.name + "/o/"
	escaped := strings.TrimPrefix(r.URL.Path, prefix)
	// The store must have escaped the slashes; net/http has already decoded %2F
	// for us in r.URL.Path, so read the raw path to see what was sent.
	if strings.Contains(strings.TrimPrefix(r.URL.EscapedPath(), prefix), "/") {
		b.fail(w, http.StatusNotFound, "object name was not escaped")
		return
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if name, err := url.PathUnescape(escaped); err == nil {
		b.reads[name]++
	}

	object, ok := b.objects[escaped]
	if !ok {
		b.fail(w, http.StatusNotFound, "no such object")
		return
	}

	if r.URL.Query().Get("alt") != "media" {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"name":"`+escaped+`","size":"`+strconv.Itoa(len(object.data))+`","generation":"`+strconv.FormatInt(object.generation, 10)+`","updated":"2026-01-02T03:04:05.000Z"}`)
		return
	}
	if want := r.URL.Query().Get("generation"); want != "" && want != strconv.FormatInt(object.generation, 10) {
		b.fail(w, http.StatusNotFound, "no such generation")
		return
	}
	w.Header().Set("x-goog-generation", strconv.FormatInt(object.generation, 10))
	w.Header().Set("Content-Type", "application/octet-stream")
	// ServeContent answers a Range as GCS does: 206 with the bytes it names.
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(object.data))
}

func (b *Bucket) delete(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/storage/v1/b/"+b.name+"/o/")

	b.mu.Lock()
	defer b.mu.Unlock()

	if _, ok := b.objects[name]; !ok {
		b.fail(w, http.StatusNotFound, "no such object")
		return
	}
	delete(b.objects, name)
	w.WriteHeader(http.StatusNoContent)
}

func (b *Bucket) list(w http.ResponseWriter, r *http.Request) {
	prefix := r.URL.Query().Get("prefix")

	b.mu.Lock()
	defer b.mu.Unlock()

	names := make([]string, 0, len(b.objects))
	for name := range b.objects {
		if strings.HasPrefix(name, prefix) {
			names = append(names, name)
		}
	}
	// Reverse order on purpose. GCS returns a listing sorted, and the store
	// sorts anyway; answering in the wrong order here is what proves it does.
	sort.Sort(sort.Reverse(sort.StringSlice(names)))

	items := make([]string, 0, len(names))
	for _, name := range names {
		items = append(items, `{"name":"`+name+`","md5Hash":"`+string(objectstore.DigestOf(b.objects[name].data))+`"}`)
	}

	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"items":[`+strings.Join(items, ",")+`]}`)
}

func (b *Bucket) fail(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, `{"error":{"code":`+strconv.Itoa(status)+`,"message":"`+message+`"}}`)
}

// Object returns what the bucket holds under the given object name, which
// includes any prefix the store applied.
func (b *Bucket) Object(name string) ([]byte, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()

	object, ok := b.objects[name]
	return object.data, ok
}

// Keys names every object in the bucket, sorted, so a failure message can say
// what is actually there.
func (b *Bucket) Keys() []string {
	b.mu.Lock()
	defer b.mu.Unlock()

	names := make([]string, 0, len(b.objects))
	for name := range b.objects {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Generations maps every object name to the generation it currently holds, so a
// test can assert which objects a second run left untouched.
func (b *Bucket) Generations() map[string]int64 {
	b.mu.Lock()
	defer b.mu.Unlock()

	found := make(map[string]int64, len(b.objects))
	for name, object := range b.objects {
		found[name] = object.generation
	}
	return found
}

// Put writes an object directly, unconditionally, as something other than cappy
// would: an operator's own file, or a state a test needs to start from.
func (b *Bucket) Put(name string, data []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.next++
	b.objects[name] = storedObject{data: data, generation: b.next}
}

// Remove deletes an object. Nothing in cappy deletes — the port has no such
// operation — so this exists only to put a bucket into a state cappy can reach
// but not create, such as the half-written pair an interrupted run leaves.
func (b *Bucket) Remove(name string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	delete(b.objects, name)
}

// Reads is how many times the object called name was downloaded or stat'd.
func (b *Bucket) Reads(name string) int {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.reads[name]
}

// Authorizations is the Authorization header of every request the bucket has
// seen, in order.
func (b *Bucket) Authorizations() []string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return append([]string(nil), b.seen...)
}
