package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// The kinds of event the stream carries. A client draws each where its
// screen keeps that kind: a notice as a toast, NOTIFY and the questions on
// their tabs, a log line on the log tab, indicators in the header, and a
// board event, a reading the worker took behind the board, by reading the
// board again.
const (
	EventNotice     = "notice"
	EventNotify     = "notify"
	EventQuestion   = "question"
	EventLog        = "log"
	EventIndicators = "indicators"
	EventBoard      = "board"
)

// heartbeat is how often an idle stream says it is still open: under a
// proxy's idle timeout, so a quiet hour is not a dropped connection.
const heartbeat = 25 * time.Second

// Event is one thing that happened on the worker, numbered in the order it
// was published. The number is the stream's Last-Event-ID.
type Event struct {
	ID   uint64
	Kind string
	Data json.RawMessage
}

// Broker holds the last events published, so a client reconnecting with the
// last id it saw is sent what it missed — and told plainly when what it
// missed is older than anything still held, rather than given a silence that
// reads as nothing having happened.
type Broker struct {
	mu          sync.Mutex
	held        []Event
	capacity    int
	next        uint64
	subscribers map[chan Event]struct{}
}

// NewBroker holds the last capacity events.
func NewBroker(capacity int) *Broker {
	if capacity < 1 {
		capacity = 1
	}
	return &Broker{capacity: capacity, next: 1, subscribers: map[chan Event]struct{}{}}
}

// Publish numbers an event and sends it to every subscriber. A subscriber
// too slow to take it misses it live and is dropped, so its client
// reconnects and is sent it from the backlog, or told it is gone.
func (b *Broker) Publish(kind string, data any) {
	raw, err := json.Marshal(data)
	if err != nil {
		raw, _ = json.Marshal(fmt.Sprint(data))
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	event := Event{ID: b.next, Kind: kind, Data: raw}
	b.next++
	b.held = append(b.held, event)
	if len(b.held) > b.capacity {
		b.held = b.held[len(b.held)-b.capacity:]
	}
	for ch := range b.subscribers {
		select {
		case ch <- event:
		default:
			delete(b.subscribers, ch)
			close(ch)
		}
	}
}

// Subscribe answers what was published after the given id that is still
// held, whether anything after it is no longer held, and the live events
// from here on, until stop. An id of zero asks for nothing missed.
func (b *Broker) Subscribe(after uint64) (backlog []Event, gap bool, live <-chan Event, stop func()) {
	ch := make(chan Event, 64)
	b.mu.Lock()
	defer b.mu.Unlock()
	if after > 0 {
		for _, e := range b.held {
			if e.ID > after {
				backlog = append(backlog, e)
			}
		}
		// An id this broker never numbered is one a restarted worker's
		// predecessor did: everything after it is lost, not nothing.
		gap = after >= b.next || len(b.held) > 0 && after+1 < b.held[0].ID
	}
	b.subscribers[ch] = struct{}{}
	return backlog, gap, ch, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if _, open := b.subscribers[ch]; open {
			delete(b.subscribers, ch)
			close(ch)
		}
	}
}

// stream answers GET /v1/events as server-sent events. A gap is one `gap`
// event before the backlog: the client refetches its reads.
func (e *Endpoint) stream(w http.ResponseWriter, r *http.Request) int {
	var after uint64
	if last := r.Header.Get("Last-Event-ID"); last != "" {
		id, err := strconv.ParseUint(last, 10, 64)
		if err != nil {
			return e.refuse(w, r, "events", fmt.Errorf("%w: Last-Event-ID %q is not an event's number", ErrInvalid, last))
		}
		after = id
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		return e.refuse(w, r, "events", errors.New("the response cannot be flushed"))
	}
	backlog, gap, live, stop := e.ports.Events.Subscribe(after)
	defer stop()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if gap {
		_, _ = fmt.Fprintf(w, "event: gap\ndata: {\"after\":%d}\n\n", after)
	}
	for _, event := range backlog {
		writeEvent(w, event)
	}
	flusher.Flush()

	ticker := time.NewTicker(heartbeat)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return http.StatusOK
		case <-ticker.C:
			_, _ = fmt.Fprint(w, ": open\n\n")
		case event, open := <-live:
			if !open {
				return http.StatusOK
			}
			writeEvent(w, event)
		}
		flusher.Flush()
	}
}

func writeEvent(w http.ResponseWriter, event Event) {
	_, _ = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", event.ID, event.Kind, event.Data)
}
