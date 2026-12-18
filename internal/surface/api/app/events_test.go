package app_test

import (
	"bufio"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/surface/api/app"
)

func TestASubscriberResumesAfterTheLastEventItSaw(t *testing.T) {
	broker := app.NewBroker(8)
	for _, kind := range []string{app.EventNotice, app.EventNotify, app.EventQuestion} {
		broker.Publish(kind, map[string]string{"kind": kind})
	}

	backlog, gap, live, stop := broker.Subscribe(1)
	defer stop()
	if gap {
		t.Error("a held event was reported as lost")
	}
	if len(backlog) != 2 || backlog[0].ID != 2 || backlog[1].Kind != app.EventQuestion {
		t.Fatalf("backlog = %+v, want events 2 and 3", backlog)
	}

	broker.Publish(app.EventLog, "a line")
	select {
	case e := <-live:
		if e.ID != 4 || e.Kind != app.EventLog {
			t.Errorf("live = %+v", e)
		}
	case <-time.After(time.Second):
		t.Fatal("a published event never reached a subscriber")
	}
}

func TestAnEventTheBrokerNoLongerHoldsIsAGapAndNotSilence(t *testing.T) {
	broker := app.NewBroker(2)
	for range 5 {
		broker.Publish(app.EventLog, "x")
	}
	backlog, gap, _, stop := broker.Subscribe(1)
	defer stop()
	if !gap {
		t.Error("events 2 and 3 were evicted and the subscriber was not told")
	}
	if len(backlog) != 2 || backlog[0].ID != 4 {
		t.Errorf("backlog = %+v, want what is still held", backlog)
	}

	// A fresh subscriber asked for nothing in particular: no gap.
	if _, gap, _, stop := broker.Subscribe(0); gap {
		t.Error("a first connection was told it lost events")
	} else {
		stop()
	}
}

func TestTheStreamIsServerSentEventsResumableByLastEventID(t *testing.T) {
	f := &fake{}
	p := ports(f)
	p.Events.Publish(app.EventNotice, map[string]string{"title": "one"})
	p.Events.Publish(app.EventNotify, map[string]string{"text": "two"})
	endpoint, err := app.New(console.Default(), p, app.Operator("operator@example.com"), operatorRoster(t), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(endpoint.Handler())
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/v1/events", nil)
	req.Header.Set("Last-Event-ID", "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("Content-Type = %q", ct)
	}

	lines := bufio.NewScanner(resp.Body)
	read := func() string {
		var frame []string
		for lines.Scan() {
			if lines.Text() == "" {
				return strings.Join(frame, "\n")
			}
			frame = append(frame, lines.Text())
		}
		return strings.Join(frame, "\n")
	}
	if got := read(); got != "id: 2\nevent: notify\ndata: {\"text\":\"two\"}" {
		t.Errorf("first frame = %q, want event 2 alone", got)
	}
	p.Events.Publish(app.EventIndicators, map[string]bool{"held": true})
	if got := read(); got != "id: 3\nevent: indicators\ndata: {\"held\":true}" {
		t.Errorf("live frame = %q", got)
	}
}

func TestALastEventIDThatIsNoNumberIsAnInvalidRequest(t *testing.T) {
	h := serve(t, &fake{}, app.Operator("operator@example.com"))
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://localhost/v1/events", nil)
	req.Header.Set("Last-Event-ID", "yesterday")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}
