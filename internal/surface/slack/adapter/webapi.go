// Package adapter is the Slack surface's transport: Socket Mode, an outbound
// websocket, for the events, and four Web API calls by hand for the answers —
// reactions.add, conversations.replies, chat.getPermalink and
// chat.postMessage — over internal/platform/httpx, as
// internal/intake/adapter/slack's reader is written.
//
// Socket Mode and not the Events API, because the Events API is Slack POSTing
// each event to a public URL of ours: a fifth kind of inbound HTTP request,
// which AGENTS.md's inbound rule refuses without an argument of its own, and
// a second public route beside the GitHub webhook on the listener that
// writes. Over Socket Mode the worker dials out and holds no route at all.
//
// github.com/coder/websocket and not another, because Socket Mode is a
// websocket and the standard library has no client: it is pure Go with no
// dependencies of its own, takes a context on every call, and answers
// Slack's pings while reading. Rejected: slack-go/slack, a large SDK pulling
// gorilla/websocket in and duplicating the Web API client cappy already
// writes by hand; gorilla/websocket, which takes no context; and
// golang.org/x/net/websocket, whose own documentation points at coder's.
// depguard's `slack-websocket` keeps it in this package.
//
// The credentials are CAPPY_SLACK_BOT_TOKEN (xoxb, the four calls) and
// CAPPY_SLACK_APP_TOKEN (xapp, connections:write, the socket), resolved by
// cmd/cappy-worker and handed in: never CAPPY_SLACK_TOKEN, the intake reader's,
// which only cmd/cappy-corpus links. The app they belong to is manifest.yaml's.
package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/platform/httpx"
	"github.com/morris-frank/cappy/internal/surface/slack/app"
)

const (
	// BaseURL is Slack's Web API host; WithBaseURL is a fixture server's.
	BaseURL = "https://slack.com"

	reactPath     = "/api/reactions.add"
	repliesPath   = "/api/conversations.replies"
	permalinkPath = "/api/chat.getPermalink"
	postPath      = "/api/chat.postMessage"
	openPath      = "/api/apps.connections.open"

	// callTimeout bounds one Web API call: every answer here is a few
	// kilobytes of JSON.
	callTimeout = 30 * time.Second
	// maxBody caps what is read of one answer: a long thread, not a channel.
	maxBody = 4 << 20
	// pageSize is conversations.replies' page, Slack's own suggested 200.
	pageSize = 200
)

// Client is the Slack app's two tokens and the calls they make.
type Client struct {
	bot, app string
	http     *http.Client
	base     string
	// retry is how long Listen waits before reopening a socket that failed,
	// doubled to a minute while it keeps failing.
	retry time.Duration
}

// Option customises a Client.
type Option func(*Client)

// WithHTTPClient replaces the client every call and the socket's handshake
// go through.
func WithHTTPClient(client *http.Client) Option {
	return func(c *Client) {
		if client != nil {
			c.http = client
		}
	}
}

// WithBaseURL redirects the Web API. Only a fixture server uses it.
func WithBaseURL(raw string) Option {
	return func(c *Client) { c.base = strings.TrimSuffix(raw, "/") }
}

// New is a Client for the bot token and the app-level token.
func New(botToken, appToken string, opts ...Option) *Client {
	c := &Client{bot: botToken, app: appToken, http: httpx.New(), base: BaseURL, retry: time.Second}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

var _ app.WebAPI = (*Client)(nil)

// Error is Slack refusing a call: its own error string, from an envelope
// that arrived with HTTP 200 as Slack's refusals do, or the HTTP status.
type Error struct {
	Method     string
	StatusCode int
	Code       string
}

func (e *Error) Error() string {
	if e.Code != "" {
		return "slack: " + e.Method + ": " + e.Code
	}
	return fmt.Sprintf("slack: %s: HTTP %d", e.Method, e.StatusCode)
}

// answer is the envelope every method answers with; ok is read before
// anything else in it is believed.
type answer struct {
	OK               bool            `json:"ok"`
	Error            string          `json:"error"`
	Messages         []replyMessage  `json:"messages"`
	Permalink        string          `json:"permalink"`
	URL              string          `json:"url"`
	ResponseMetadata json.RawMessage `json:"response_metadata"`
}

type replyMessage struct {
	User  string `json:"user"`
	BotID string `json:"bot_id"`
	Text  string `json:"text"`
	TS    string `json:"ts"`
}

// React adds the reaction; one already there is the reaction wanted.
func (c *Client) React(ctx context.Context, channel, ts, name string) error {
	_, err := c.post(ctx, c.bot, reactPath, map[string]string{"channel": channel, "timestamp": ts, "name": name})
	if code(err) == "already_reacted" {
		return nil
	}
	return err
}

// Reply posts text into the thread rooted at threadTS.
func (c *Client) Reply(ctx context.Context, channel, threadTS, text string) error {
	_, err := c.post(ctx, c.bot, postPath, map[string]string{"channel": channel, "thread_ts": threadTS, "text": text})
	return err
}

// Post posts text to the channel itself, in no thread: chat.postMessage, the
// method Reply spends, without thread_ts.
func (c *Client) Post(ctx context.Context, channel, text string) error {
	_, err := c.post(ctx, c.bot, postPath, map[string]string{"channel": channel, "text": text})
	return err
}

// Thread is every message of the thread rooted at ts, page by page.
func (c *Client) Thread(ctx context.Context, channel, ts string) ([]app.Message, error) {
	var thread []app.Message
	cursor := ""
	for {
		query := url.Values{"channel": {channel}, "ts": {ts}, "limit": {fmt.Sprint(pageSize)}}
		if cursor != "" {
			query.Set("cursor", cursor)
		}
		got, err := c.get(ctx, repliesPath, query)
		if err != nil {
			return nil, err
		}
		for _, m := range got.Messages {
			thread = append(thread, app.Message{User: m.User, BotID: m.BotID, Text: m.Text, TS: m.TS})
		}
		var meta struct {
			NextCursor string `json:"next_cursor"`
		}
		_ = json.Unmarshal(got.ResponseMetadata, &meta)
		if meta.NextCursor == "" || meta.NextCursor == cursor {
			return thread, nil
		}
		cursor = meta.NextCursor
	}
}

// Permalink is the link Slack gives the message at ts.
func (c *Client) Permalink(ctx context.Context, channel, ts string) (string, error) {
	got, err := c.get(ctx, permalinkPath, url.Values{"channel": {channel}, "message_ts": {ts}})
	if err != nil {
		return "", err
	}
	if got.Permalink == "" {
		return "", &Error{Method: permalinkPath, Code: "no permalink in the answer"}
	}
	return got.Permalink, nil
}

// get is a Web API GET with the bot token, which httpx may retry.
func (c *Client) get(ctx context.Context, path string, query url.Values) (answer, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path+"?"+query.Encode(), nil)
	if err != nil {
		return answer{}, err
	}
	return c.do(req, c.bot, path)
}

// post is a Web API POST of a JSON body, never retried.
func (c *Client) post(ctx context.Context, token, path string, body any) (answer, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	raw, err := json.Marshal(body)
	if err != nil {
		return answer{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, bytes.NewReader(raw))
	if err != nil {
		return answer{}, err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	return c.do(req, token, path)
}

func (c *Client) do(req *http.Request, token, path string) (answer, error) {
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.http.Do(req)
	if err != nil {
		return answer{}, fmt.Errorf("slack: %s: %w", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return answer{}, fmt.Errorf("slack: %s: %w", path, err)
	}
	if resp.StatusCode != http.StatusOK {
		return answer{}, &Error{Method: path, StatusCode: resp.StatusCode}
	}
	var got answer
	if err := json.Unmarshal(raw, &got); err != nil {
		return answer{}, fmt.Errorf("slack: %s: %w", path, err)
	}
	if !got.OK {
		return answer{}, &Error{Method: path, StatusCode: resp.StatusCode, Code: got.Error}
	}
	return got, nil
}

func code(err error) string {
	var refused *Error
	if errors.As(err, &refused) {
		return refused.Code
	}
	return ""
}
