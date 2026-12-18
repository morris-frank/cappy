package adapter_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/morris-frank/cappy/internal/platform/httpx"
	"github.com/morris-frank/cappy/internal/surface/slack/adapter"
	"github.com/morris-frank/cappy/internal/surface/slack/app"
)

// fakeSlack is Slack's Web API and its Socket Mode endpoint in one server.
// Each socket opened is sent the next script, and what it reads back is
// recorded; opens counts apps.connections.open.
type fakeSlack struct {
	t       *testing.T
	srv     *httptest.Server
	mu      sync.Mutex
	opens   int
	scripts [][]string
	acks    []string
	calls   []string
	bodies  []map[string]string
	auth    []string
}

func newFakeSlack(t *testing.T, scripts ...[]string) *fakeSlack {
	f := &fakeSlack{t: t, scripts: scripts}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/apps.connections.open", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.opens++
		f.auth = append(f.auth, r.Header.Get("Authorization"))
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "url": "ws" + strings.TrimPrefix(f.srv.URL, "http") + "/socket"})
	})
	mux.HandleFunc("/socket", f.socket)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.calls = append(f.calls, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
		f.auth = append(f.auth, r.Header.Get("Authorization"))
		if r.Method == http.MethodPost {
			var body map[string]string
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &body)
			f.bodies = append(f.bodies, body)
		}
		f.mu.Unlock()
		switch r.URL.Path {
		case "/api/conversations.replies":
			if r.URL.Query().Get("cursor") == "" {
				_, _ = io.WriteString(w, `{"ok":true,"messages":[{"user":"U1","text":"root","ts":"1.1"}],"response_metadata":{"next_cursor":"next"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"ok":true,"messages":[{"bot_id":"B2","text":"reply","ts":"1.2"}]}`)
		case "/api/chat.getPermalink":
			_, _ = io.WriteString(w, `{"ok":true,"permalink":"https://x.slack.com/archives/C1/p11"}`)
		case "/api/reactions.add":
			_, _ = io.WriteString(w, `{"ok":false,"error":"already_reacted"}`)
		case "/api/chat.postMessage":
			_, _ = io.WriteString(w, `{"ok":false,"error":"not_in_channel"}`)
		}
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeSlack) socket(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		f.t.Error(err)
		return
	}
	defer func() { _ = conn.CloseNow() }()
	f.mu.Lock()
	var script []string
	if len(f.scripts) > 0 {
		script, f.scripts = f.scripts[0], f.scripts[1:]
	}
	f.mu.Unlock()
	ctx := r.Context()
	go func() {
		for {
			_, raw, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var ack struct {
				EnvelopeID string `json:"envelope_id"`
			}
			_ = json.Unmarshal(raw, &ack)
			f.mu.Lock()
			f.acks = append(f.acks, ack.EnvelopeID)
			f.mu.Unlock()
		}
	}()
	for _, msg := range script {
		if err := conn.Write(ctx, websocket.MessageText, []byte(msg)); err != nil {
			return
		}
	}
	<-ctx.Done()
}

func (f *fakeSlack) client() *adapter.Client {
	return adapter.New("xoxb-bot", "xapp-app", adapter.WithBaseURL(f.srv.URL), adapter.WithHTTPClient(httpx.New(httpx.WithRetry(1, 0))))
}

func (f *fakeSlack) snapshot() (int, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.opens, append([]string(nil), f.acks...)
}

func eventsAPI(envelope, eventID, text string) string {
	return `{"type":"events_api","envelope_id":"` + envelope + `","payload":{"type":"event_callback","event_id":"` + eventID +
		`","api_app_id":"AMARIO","authorizations":[{"user_id":"UMARIO","is_bot":true}],"event":{"type":"app_mention","user":"U1","text":"` +
		text + `","ts":"1.3","thread_ts":"1.1","channel":"C1"}}}`
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Every envelope is acknowledged, a redelivery and one this surface ignores
// alike, and each event reaches the handler read as the surface's own: the
// dedupe is app's, so the adapter hands both deliveries on.
func TestEveryEnvelopeIsAcknowledgedAndEveryEventHandedOn(t *testing.T) {
	f := newFakeSlack(t, []string{
		`{"type":"hello","num_connections":1}`,
		eventsAPI("env-1", "Ev1", "<@UMARIO> save it"),
		eventsAPI("env-2", "Ev1", "<@UMARIO> save it"),
		`{"type":"slash_commands","envelope_id":"env-3","payload":{}}`,
	})
	var mu sync.Mutex
	var events []app.Event
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.client().Listen(ctx, func(_ context.Context, e app.Event) {
			mu.Lock()
			defer mu.Unlock()
			events = append(events, e)
		})
	}()
	waitFor(t, func() bool {
		_, acks := f.snapshot()
		mu.Lock()
		defer mu.Unlock()
		return len(acks) == 3 && len(events) == 2
	})
	cancel()
	<-done

	if _, acks := f.snapshot(); strings.Join(acks, ",") != "env-1,env-2,env-3" {
		t.Errorf("acks = %v, want every envelope once", acks)
	}
	e := events[0]
	want := app.Event{ID: "Ev1", Type: "app_mention", Channel: "C1", User: "U1", Text: "<@UMARIO> save it", TS: "1.3", ThreadTS: "1.1", Self: "UMARIO", SelfApp: "AMARIO"}
	if e != want {
		t.Errorf("event = %+v\nwant    %+v", e, want)
	}
	if f.auth[0] != "Bearer xapp-app" {
		t.Errorf("the socket was opened with %q, want the app-level token", f.auth[0])
	}
}

// Slack's "disconnect" asks for a fresh socket, and it is opened at once.
func TestADisconnectOpensAFreshSocket(t *testing.T) {
	f := newFakeSlack(t,
		[]string{`{"type":"disconnect","reason":"refresh_requested"}`},
		[]string{eventsAPI("env-after", "Ev2", "after")},
	)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.client().Listen(ctx, func(context.Context, app.Event) {})
	}()
	waitFor(t, func() bool {
		opens, acks := f.snapshot()
		return opens == 2 && len(acks) == 1
	})
	cancel()
	<-done
}

// The four Web API calls: the thread read page by page, the permalink, and
// the writes — a reaction, a reply in a thread, a post to a channel — every one with the bot token; an existing reaction is the
// reaction wanted, and Slack's own refusal is said by its code.
func TestTheWebAPICalls(t *testing.T) {
	f := newFakeSlack(t)
	c := f.client()
	ctx := t.Context()

	thread, err := c.Thread(ctx, "C1", "1.1")
	if err != nil {
		t.Fatal(err)
	}
	if len(thread) != 2 || thread[0] != (app.Message{User: "U1", Text: "root", TS: "1.1"}) || thread[1].BotID != "B2" {
		t.Errorf("thread = %+v", thread)
	}
	if link, err := c.Permalink(ctx, "C1", "1.1"); err != nil || link != "https://x.slack.com/archives/C1/p11" {
		t.Errorf("permalink = %q, %v", link, err)
	}
	if err := c.React(ctx, "C1", "1.3", "eyes"); err != nil {
		t.Errorf("an existing reaction failed: %v", err)
	}
	if err := c.Reply(ctx, "C1", "1.1", "saved"); err == nil || !strings.Contains(err.Error(), "not_in_channel") {
		t.Errorf("a refused reply = %v, want Slack's code", err)
	}
	if err := c.Post(ctx, "C9", "wave"); err == nil || !strings.Contains(err.Error(), "not_in_channel") {
		t.Errorf("a refused post = %v, want Slack's code", err)
	}

	for _, auth := range f.auth {
		if auth != "Bearer xoxb-bot" {
			t.Errorf("a Web API call carried %q, want the bot token", auth)
		}
	}
	if want := (map[string]string{"channel": "C1", "timestamp": "1.3", "name": "eyes"}); !same(f.bodies[0], want) {
		t.Errorf("reactions.add body = %v", f.bodies[0])
	}
	if want := (map[string]string{"channel": "C1", "thread_ts": "1.1", "text": "saved"}); !same(f.bodies[1], want) {
		t.Errorf("chat.postMessage body = %v", f.bodies[1])
	}
	if want := (map[string]string{"channel": "C9", "text": "wave"}); !same(f.bodies[2], want) {
		t.Errorf("a channel post's body = %v, want no thread_ts", f.bodies[2])
	}
}

func same(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
