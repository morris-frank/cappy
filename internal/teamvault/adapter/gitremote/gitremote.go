// Package gitremote is the team vault's git remote: git's smart-HTTP
// protocol — info/refs, git-upload-pack and git-receive-pack — answered by
// proxying each request to the one upstream repository, whose credential
// only this package holds. A teammate clones and pushes through it with no
// GitHub seat of their own.
//
// Every request names a caller or is 401; who the caller is, is the
// composition root's to say (`cappy-corpus serve` reads the IAP assertion).
// Reading is open to every caller. Writing is gated here, before anything
// is forwarded (receive.go): only main, only a fast-forward, only commits
// the caller authored. A refusal is written in words as GitHub's own are —
// `remote: error:` lines and a rejected ref — and nothing reaches the
// upstream. A link in a changed note that resolves nowhere in the team tree,
// by `cappy vault check`'s rule (links.go), is a `remote: warning:` line and
// no refusal: `cappy watch` pushes unattended, so a refused note would hold
// back every later edit behind it.
//
// HTTP is stateless and the upstream session (SSH, ssh.go) is not, so each
// request is one session: its advertisement is read and, for info/refs,
// answered (upload-pack's version 2 one, naming no ref, as held: v2Held); for a POST discarded, the request body written in its place,
// and the response streamed back. A receive is checked against its own pack,
// which the advertisement asks to be self-contained (`no-thin`): the proxy
// holds no copy of the vault. Git LFS's objects are not GitHub's: LFS
// (lfs.go) keeps them in the team's bucket.
package gitremote

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	uploadPack  = "git-upload-pack"
	receivePack = "git-receive-pack"
)

// Session is one upstream git service: its stdin, its stdout, and the wait
// that ends it.
type Session struct {
	In   io.WriteCloser
	Out  io.Reader
	Wait func() error
}

// Upstream opens a session of service ("git-upload-pack" or
// "git-receive-pack") on the repository, protocol being GIT_PROTOCOL's value
// or empty for version 0.
type Upstream interface {
	Open(ctx context.Context, service, protocol string) (Session, error)
}

// Caller answers who sent r, and false when nobody verified is known.
type Caller func(r *http.Request) (string, bool)

// Proxy answers git's smart-HTTP routes at its root: GET /info/refs, POST
// /git-upload-pack and POST /git-receive-pack.
type Proxy struct {
	upstream Upstream
	caller   Caller
	logger   *slog.Logger

	mu       sync.Mutex
	v2       []byte // upload-pack's version 2 advertisement, as last read
	v2Listed time.Time
}

// v2Held is how long upload-pack's version 2 advertisement is answered as
// held: it lists capabilities and no ref, so every fetch's first request need
// not open a session upstream, ~1.1 s each from serve (P3, 2026-11-19).
const v2Held = 10 * time.Minute

// New builds the proxy in front of upstream.
func New(upstream Upstream, caller Caller, logger *slog.Logger) *Proxy {
	return &Proxy{upstream: upstream, caller: caller, logger: logger}
}

// maxRequest bounds a request body held in memory to be checked: a receive's
// whole pack. The vault is notes, and a push past this is not one.
const maxRequest = 256 << 20

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	caller, known := p.caller(r)
	if !known {
		http.Error(w, "unverified", http.StatusUnauthorized)
		return
	}
	// A clone or a push outlasts serve's read timeout, as an upload does.
	_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/info/refs":
		p.advertise(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/"+uploadPack:
		p.forward(w, r, uploadPack, protocol(r, uploadPack), nil, nil)
	case r.Method == http.MethodPost && r.URL.Path == "/"+receivePack:
		p.receive(w, r, caller)
	default:
		http.Error(w, "the team vault answers git's smart-HTTP protocol only", http.StatusNotFound)
	}
}

// protocol is the GIT_PROTOCOL a request asks for. Only upload-pack has a
// version 2; receive-pack is version 0 whatever is asked.
func protocol(r *http.Request, service string) string {
	if service == uploadPack && strings.Contains(r.Header.Get("Git-Protocol"), "version=2") {
		return "version=2"
	}
	return ""
}

func (p *Proxy) advertise(w http.ResponseWriter, r *http.Request) {
	service := r.URL.Query().Get("service")
	if service != uploadPack && service != receivePack {
		http.Error(w, "the team vault answers git's smart-HTTP protocol only", http.StatusForbidden)
		return
	}
	version := protocol(r, service)
	advertisement, err := p.advertisement(r.Context(), service, version)
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	if service == receivePack {
		advertisement = withCapability(advertisement, "no-thin")
	}
	w.Header().Set("Content-Type", "application/x-"+service+"-advertisement")
	w.Header().Set("Cache-Control", "no-cache")
	if version == "" {
		_, _ = w.Write(pkt("# service=" + service + "\n"))
		_, _ = w.Write(flush)
	}
	_, _ = w.Write(advertisement)
}

// advertisement is service's upstream advertisement under version, read in a
// session that asks for nothing; upload-pack's version 2 one as held.
func (p *Proxy) advertisement(ctx context.Context, service, version string) ([]byte, error) {
	cacheable := service == uploadPack && version != ""
	if cacheable {
		p.mu.Lock()
		held, listed := p.v2, p.v2Listed
		p.mu.Unlock()
		if held != nil && time.Since(listed) < v2Held {
			return held, nil
		}
	}
	session, err := p.upstream.Open(ctx, service, version)
	if err != nil {
		return nil, err
	}
	advertisement, err := readSection(session.Out)
	// A flush ends a session that asked for nothing, in either version.
	_, _ = session.In.Write(flush)
	_ = session.In.Close()
	if waitErr := session.Wait(); err == nil {
		err = waitErr
	}
	if err != nil {
		return nil, err
	}
	if cacheable {
		p.mu.Lock()
		p.v2, p.v2Listed = advertisement, time.Now()
		p.mu.Unlock()
	}
	return advertisement, nil
}

func (p *Proxy) receive(w http.ResponseWriter, r *http.Request, caller string) {
	body, err := requestBody(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	held, err := io.ReadAll(io.LimitReader(body, maxRequest+1))
	if err != nil {
		http.Error(w, "the push did not arrive whole", http.StatusBadRequest)
		return
	}
	if len(held) > maxRequest {
		http.Error(w, "the push is larger than the team vault takes", http.StatusRequestEntityTooLarge)
		return
	}
	push, err := parsePush(held)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	refusals := Refuse(push, caller)
	if len(refusals) > 0 {
		p.logger.InfoContext(r.Context(), "team vault: a push was refused", "reasons", len(refusals))
		w.Header().Set("Content-Type", "application/x-"+receivePack+"-result")
		_, _ = w.Write(refusal(push, refusals))
		return
	}
	warnings, err := p.deadLinks(r.Context(), push)
	if err != nil {
		p.logger.WarnContext(r.Context(), "team vault: a push's links went unchecked", "err", err)
	}
	if len(warnings) > 0 {
		p.logger.WarnContext(r.Context(), "team vault: a push carries dead links", "caller", caller, "links", len(warnings))
	}
	p.forward(w, r, receivePack, "", held, warning(push, warnings))
}

// forward runs one POST as one upstream session: the advertisement is
// discarded, held (or the request body) written in its place, and the
// response streamed back as it comes, after preface.
func (p *Proxy) forward(w http.ResponseWriter, r *http.Request, service, version string, held, preface []byte) {
	var body io.Reader = bytes.NewReader(held)
	if held == nil {
		var err error
		if body, err = requestBody(r); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	session, err := p.upstream.Open(r.Context(), service, version)
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	if _, err := readSection(session.Out); err != nil {
		_ = session.In.Close()
		_ = session.Wait()
		p.unavailable(w, r, err)
		return
	}
	go func() {
		_, _ = io.Copy(session.In, body)
		_ = session.In.Close()
	}()
	w.Header().Set("Content-Type", "application/x-"+service+"-result")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(preface)
	_, copyErr := io.Copy(flushing{w}, session.Out)
	// Upload-pack's version 0 ends a negotiation round by hanging up on it, so
	// a session's exit status says nothing the client has not already read.
	if err := errors.Join(copyErr, session.Wait()); err != nil {
		p.logger.DebugContext(r.Context(), "team vault: an upstream session ended unclean", "service", service, "err", err)
	}
}

func (p *Proxy) unavailable(w http.ResponseWriter, r *http.Request, err error) {
	p.logger.WarnContext(r.Context(), "team vault: the upstream is unreachable", "err", err)
	http.Error(w, "the team vault's upstream is unreachable", http.StatusBadGateway)
}

func requestBody(r *http.Request) (io.Reader, error) {
	if r.Header.Get("Content-Encoding") != "gzip" {
		return r.Body, nil
	}
	body, err := gzip.NewReader(r.Body)
	if err != nil {
		return nil, fmt.Errorf("the request is not the gzip it says: %w", err)
	}
	return body, nil
}

// flushing hands each write to the client as it comes, so a clone's
// progress is live.
type flushing struct{ w http.ResponseWriter }

func (f flushing) Write(b []byte) (int, error) {
	n, err := f.w.Write(b)
	_ = http.NewResponseController(f.w).Flush()
	return n, err
}
