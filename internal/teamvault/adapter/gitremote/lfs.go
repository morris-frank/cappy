package gitremote

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"time"

	"github.com/morris-frank/cappy/internal/platform/objectstore"
)

// LFS answers Git LFS's API beside the proxy: POST /objects/batch and POST
// /verify, under the remote's /info/lfs. The bytes are the team's own, kept
// in the bucket under prefix and named by their oid, not GitHub's LFS: the
// batch answer hands out signed URLs, so a recording passes between git-lfs
// and the bucket and never through serve, whose platform caps a request at
// 32 MiB. Every verified caller may fetch and upload; what an upload names is
// checked by verify, which hashes what arrived.
//
// An oid's object is written once: the grant serve signs with creates under
// its prefix and replaces nothing, so an object whose bytes do not hash to its
// name stays until an operator removes it, and verify says so on every push.
type LFS struct {
	objects LFSObjects
	prefix  string
	caller  Caller
	verify  func(r *http.Request) string
	logger  *slog.Logger
}

// LFSObjects is the bucket LFS keeps objects in.
type LFSObjects interface {
	objectstore.Opener
	objectstore.URLSigner
	objectstore.UploadURLSigner
}

// NewLFS builds the LFS API over objects under prefix; verifyURL is the
// absolute URL a client reaches this handler's /verify at, as it called r.
func NewLFS(objects LFSObjects, prefix string, caller Caller, verifyURL func(r *http.Request) string, logger *slog.Logger) *LFS {
	return &LFS{objects: objects, prefix: prefix, caller: caller, verify: verifyURL, logger: logger}
}

const (
	lfsMedia = "application/vnd.git-lfs+json"
	// lfsURLTTL is how long a handed-out URL lives: one push or fetch.
	lfsURLTTL = time.Hour
	// maxLFSRequest bounds a batch's JSON; git-lfs sends at most 100 objects.
	maxLFSRequest = 1 << 20
)

var oidPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

type lfsObject struct {
	OID  string `json:"oid"`
	Size int64  `json:"size"`
}

type lfsAction struct {
	Href      string            `json:"href"`
	Header    map[string]string `json:"header,omitempty"`
	ExpiresIn int               `json:"expires_in,omitempty"`
}

type lfsAnswer struct {
	lfsObject
	Authenticated bool                 `json:"authenticated,omitempty"`
	Actions       map[string]lfsAction `json:"actions,omitempty"`
	Error         *lfsError            `json:"error,omitempty"`
}

type lfsError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (l *LFS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if _, known := l.caller(r); !known {
		lfsRefuse(w, http.StatusUnauthorized, "unverified")
		return
	}
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/objects/batch":
		l.batch(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/verify":
		l.check(w, r)
	default:
		lfsRefuse(w, http.StatusNotFound, "the team vault answers Git LFS's batch and verify only")
	}
}

func (l *LFS) batch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Operation string      `json:"operation"`
		Objects   []lfsObject `json:"objects"`
		HashAlgo  string      `json:"hash_algo"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxLFSRequest)).Decode(&req); err != nil {
		lfsRefuse(w, http.StatusUnprocessableEntity, "the batch request is not Git LFS's JSON")
		return
	}
	if req.Operation != "download" && req.Operation != "upload" {
		lfsRefuse(w, http.StatusUnprocessableEntity, fmt.Sprintf("a batch is a download or an upload, not %q", req.Operation))
		return
	}
	if req.HashAlgo != "" && req.HashAlgo != "sha256" {
		lfsRefuse(w, http.StatusConflict, "the team vault names objects by sha256 alone")
		return
	}
	answers := make([]lfsAnswer, 0, len(req.Objects))
	for _, o := range req.Objects {
		answer, err := l.answer(r, req.Operation, o)
		if err != nil {
			l.logger.WarnContext(r.Context(), "team vault: the LFS bucket is unreachable", "err", err)
			lfsRefuse(w, http.StatusBadGateway, "the team vault's LFS bucket is unreachable")
			return
		}
		answers = append(answers, answer)
	}
	w.Header().Set("Content-Type", lfsMedia)
	_ = json.NewEncoder(w).Encode(map[string]any{"transfer": "basic", "objects": answers, "hash_algo": "sha256"})
}

// answer is one object's line of a batch: where to fetch or put it, nothing
// to do when an upload is already held, or why not.
func (l *LFS) answer(r *http.Request, operation string, o lfsObject) (lfsAnswer, error) {
	answer := lfsAnswer{lfsObject: o}
	if !oidPattern.MatchString(o.OID) || o.Size < 0 {
		answer.Error = &lfsError{Code: http.StatusUnprocessableEntity, Message: "not a sha256 oid and a size"}
		return answer, nil
	}
	held, size, err := l.held(r, o.OID)
	if err != nil {
		return answer, err
	}
	key := l.prefix + o.OID
	expires := int(lfsURLTTL.Seconds())
	switch {
	case operation == "download" && !held:
		answer.Error = &lfsError{Code: http.StatusNotFound, Message: "the team vault holds no such object"}
	case operation == "download":
		href, err := l.objects.SignedURL(r.Context(), key, lfsURLTTL)
		if err != nil {
			return answer, err
		}
		answer.Size, answer.Authenticated = size, true
		answer.Actions = map[string]lfsAction{"download": {Href: href, ExpiresIn: expires}}
	case held:
		// Held already: an upload with no actions is one git-lfs skips.
	default:
		href, err := l.objects.SignedUploadURL(r.Context(), key, lfsURLTTL)
		if err != nil {
			return answer, err
		}
		answer.Authenticated = true
		answer.Actions = map[string]lfsAction{
			"upload": {Href: href, ExpiresIn: expires},
			"verify": {Href: l.verify(r), Header: credential(r), ExpiresIn: expires},
		}
	}
	return answer, nil
}

// check is verify: the object an upload named arrived whole, its bytes
// hashing to its oid.
func (l *LFS) check(w http.ResponseWriter, r *http.Request) {
	var o lfsObject
	if err := json.NewDecoder(io.LimitReader(r.Body, maxLFSRequest)).Decode(&o); err != nil || !oidPattern.MatchString(o.OID) {
		lfsRefuse(w, http.StatusUnprocessableEntity, "verify names a sha256 oid and a size")
		return
	}
	blob, err := l.objects.Open(r.Context(), l.prefix+o.OID)
	if errors.Is(err, objectstore.ErrNotFound) {
		lfsRefuse(w, http.StatusNotFound, "the upload did not arrive")
		return
	}
	if err != nil {
		l.logger.WarnContext(r.Context(), "team vault: the LFS bucket is unreachable", "err", err)
		lfsRefuse(w, http.StatusBadGateway, "the team vault's LFS bucket is unreachable")
		return
	}
	defer func() { _ = blob.Close() }()
	if blob.Size != o.Size {
		lfsRefuse(w, http.StatusUnprocessableEntity, fmt.Sprintf("%s holds %d bytes, not %d; an operator must remove it", o.OID, blob.Size, o.Size))
		return
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, blob); err != nil {
		lfsRefuse(w, http.StatusBadGateway, "the team vault's LFS bucket is unreachable")
		return
	}
	if got := hex.EncodeToString(hash.Sum(nil)); got != o.OID {
		l.logger.WarnContext(r.Context(), "team vault: an LFS object does not hash to its name", "oid", o.OID, "sha256", got)
		lfsRefuse(w, http.StatusUnprocessableEntity, fmt.Sprintf("%s holds bytes hashing to %s; an operator must remove it", o.OID, got))
		return
	}
	w.Header().Set("Content-Type", lfsMedia)
	_, _ = io.WriteString(w, "{}\n")
}

// credential is the batch's own Authorization for its verify: git-lfs sends
// verify only the headers the action names, never asking its credential
// helper.
func credential(r *http.Request) map[string]string {
	if auth := r.Header.Get("Authorization"); auth != "" {
		return map[string]string{"Authorization": auth}
	}
	return nil
}

// held is whether the bucket has oid, and its size.
func (l *LFS) held(r *http.Request, oid string) (bool, int64, error) {
	blob, err := l.objects.Open(r.Context(), l.prefix+oid)
	if errors.Is(err, objectstore.ErrNotFound) {
		return false, 0, nil
	}
	if err != nil {
		return false, 0, err
	}
	_ = blob.Close()
	return true, blob.Size, nil
}

// lfsRefuse is a whole request refused, in the message git-lfs prints.
func lfsRefuse(w http.ResponseWriter, code int, message string) {
	w.Header().Set("Content-Type", lfsMedia)
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"message": message})
}
