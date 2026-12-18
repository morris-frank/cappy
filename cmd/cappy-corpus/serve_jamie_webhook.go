package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/jamie"
	"github.com/morris-frank/cappy/internal/platform/secrets"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

// jamieWebhookPath is the one route serve answers that no identifier does
// (serveCorpus's doc says why it is public, jamieWebhook what it may do).
const jamieWebhookPath = "/jamie/webhook"

// maxJamieDelivery bounds a delivery's body. A meeting.completed delivery
// carries the meeting's transcript, which is read only to be verified.
const maxJamieDelivery = 25 << 20

// jamieWebhookInvocation is the run record's invocation for a webhook's pass,
// so a pass is told apart from `capture pull jamie`'s by what started it.
const jamieWebhookInvocation = "cappy-corpus serve: jamie webhook"

// jamieWebhook answers jamieWebhookPath.
//
// A delivery is believed only once its x-jamie-signature verifies (jamie's
// ParseSignature and Verifies), and a verified meeting.completed does one
// thing: start the pass `capture pull jamie` runs, against meetings.get, never
// against the delivery. The body is read to be verified and then dropped: it
// is never stored, because its transcript is shaped unlike meetings.get's and
// custody is meetings.get's bytes, and it is never parsed, because a pass
// names no meeting — it lists from the watermark. A forged delivery that
// somehow verified could do no more than make serve ask Jamie early what the
// hourly sweep would. Nothing is published: publication is cappy's capture render.
type jamieWebhook struct {
	secret []byte
	// hosted is whether serve's data root is the bucket. On a data root
	// directory a pass would publish to the vault, so there is no webhook.
	hosted bool
	passes *jamiePasses
	now    func() time.Time
	logger *slog.Logger
}

// newJamieWebhook reads CAPPY_JAMIE_WEBHOOK_SECRET, never CAPPY_JAMIE_API_KEY,
// which client answers for, and runs its passes for as long as ctx, serve's
// own lifetime.
func newJamieWebhook(ctx context.Context, logger *slog.Logger, client func() (jamie.API, error)) *jamieWebhook {
	secret, err := jamie.WebhookSecret()
	if err != nil && !errors.Is(err, secrets.ErrNotFound) {
		logger.WarnContext(ctx, "corpus surface: the Jamie webhook secret is unreadable, so every delivery is refused", "error", err)
	}
	return &jamieWebhook{
		secret: []byte(strings.TrimSpace(secret)),
		hosted: os.Getenv(envBucket) != "",
		passes: newJamiePasses(ctx, func(ctx context.Context) error { return webhookJamiePass(ctx, client) }, logger),
		now:    time.Now,
		logger: logger,
	}
}

// webhookJamiePass is `capture pull jamie`'s pass as serve runs it: no vault,
// and a progress nobody watches.
func webhookJamiePass(ctx context.Context, client func() (jamie.API, error)) error {
	api, err := client()
	if err != nil {
		return err
	}
	progress := newMeetingsProgress(io.Discard, false, theme.GlyphsFrom(ctx))
	defer progress.stop()
	_, err = captureJamieTo(ctx, api, "", jamieWebhookInvocation, nil, progress)
	return err
}

// serveJamieClient is serve's Jamie: stated, a test's, or the key's holder,
// resolved at each pass as the webhook always has.
func serveJamieClient(stated jamie.API) func() (jamie.API, error) {
	return func() (jamie.API, error) {
		if stated != nil {
			return stated, nil
		}
		client, err := jamieClient()
		if err != nil {
			return nil, err
		}
		return client, nil
	}
}

// withJamieWebhook mounts the webhook beside next, outside whatever identity
// rule next holds, as the worker mounts GitHub's.
func withJamieWebhook(next http.Handler, webhook *jamieWebhook) http.Handler {
	outer := http.NewServeMux()
	outer.Handle("POST "+jamieWebhookPath, webhook)
	outer.Handle("/", next)
	return outer
}

// ServeHTTP refuses before reading the body wherever it can: no secret (or no
// hosted data root) is 503, a missing, malformed or stale signature 401
// before a byte of the body is read, and a body it does not sign 401 too,
// none naming why. A verified event other than meeting.completed is 204, and
// a verified meeting.completed 202, its pass started or queued. The log line
// is the delivery, the event and the status, and nothing of the body.
func (h *jamieWebhook) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	event := r.Header.Get(jamie.EventHeader)
	status := h.deliver(w, r, event)
	h.logger.InfoContext(r.Context(), "corpus surface: jamie webhook",
		"jamie-delivery", r.Header.Get(jamie.DeliveryHeader), "event", event, "status", status)
}

func (h *jamieWebhook) deliver(w http.ResponseWriter, r *http.Request, event string) int {
	if len(h.secret) == 0 || !h.hosted {
		return refuse(w, http.StatusServiceUnavailable, "no Jamie webhook is configured")
	}
	sig, err := jamie.ParseSignature(r.Header.Get(jamie.SignatureHeader), h.now())
	if err != nil {
		return refuse(w, http.StatusUnauthorized, "unverified")
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxJamieDelivery))
	if err != nil || !sig.Verifies(h.secret, body) {
		return refuse(w, http.StatusUnauthorized, "unverified")
	}
	if event != jamie.EventMeetingCompleted {
		w.WriteHeader(http.StatusNoContent)
		return http.StatusNoContent
	}
	h.passes.start()
	w.WriteHeader(http.StatusAccepted)
	return http.StatusAccepted
}

// refuse answers status with a plain reason that names nothing of the request.
func refuse(w http.ResponseWriter, status int, reason string) int {
	http.Error(w, reason, status)
	return status
}

// jamiePasses runs the webhook's passes one at a time. A start while a pass
// runs queues at most one more, which begins when it ends: a meeting that
// completed during a pass may have been listed before it was, so one more
// pass is owed, and never more than one, since that one lists everything. So
// Jamie's five attempts of one delivery (0s, 10s, 60s, 10min, 1h) cost at
// most one pass each, and a burst of meetings ending together costs two.
// A page's fetch again from Jamie runs through exclusive, never beside a
// pass, so serve holds one Jamie pass at a time.
type jamiePasses struct {
	ctx     context.Context
	capture func(context.Context) error
	logger  *slog.Logger
	// pass is held for each pass and each exclusive run.
	pass sync.Mutex

	mu      sync.Mutex
	running bool
	queued  bool
	idle    *sync.Cond
}

func newJamiePasses(ctx context.Context, capture func(context.Context) error, logger *slog.Logger) *jamiePasses {
	p := &jamiePasses{ctx: ctx, capture: capture, logger: logger}
	p.idle = sync.NewCond(&p.mu)
	return p
}

// start runs a pass now, or queues one behind the pass running.
func (p *jamiePasses) start() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.running {
		p.queued = true
		return
	}
	p.running = true
	go p.run()
}

func (p *jamiePasses) run() {
	for {
		p.pass.Lock()
		err := p.capture(p.ctx)
		p.pass.Unlock()
		if err != nil {
			// The run record holds the failure; the hourly sweep is the retry.
			p.logger.WarnContext(p.ctx, "corpus surface: a Jamie webhook pass failed", "error", err)
		}
		p.mu.Lock()
		if !p.queued {
			p.running = false
			p.idle.Broadcast()
			p.mu.Unlock()
			return
		}
		p.queued = false
		p.mu.Unlock()
	}
}

// exclusive runs fn once no pass runs, holding off the next until fn
// returns, and answers fn's answer; ctx ending while it waits answers that.
func (p *jamiePasses) exclusive(ctx context.Context, fn func(context.Context) error) error {
	locked := make(chan struct{})
	go func() {
		p.pass.Lock()
		close(locked)
	}()
	select {
	case <-locked:
	case <-ctx.Done():
		// The lock is taken all the same, and given back at once.
		go func() { <-locked; p.pass.Unlock() }()
		return ctx.Err()
	}
	defer p.pass.Unlock()
	return fn(ctx)
}

// wait blocks until no pass runs or is queued.
func (p *jamiePasses) wait() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for p.running {
		p.idle.Wait()
	}
}
