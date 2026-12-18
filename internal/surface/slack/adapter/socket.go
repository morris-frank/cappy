package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/morris-frank/cappy/internal/surface/slack/app"
)

const (
	// readLimit is the largest Socket Mode message read: an event carrying
	// a long message, far below anything that is not one.
	readLimit = 1 << 20
	// maxRetry caps the wait between failed connections.
	maxRetry = time.Minute
)

// envelope is one Socket Mode message. Every one carrying an envelope_id is
// acknowledged, whatever it is, or Slack redelivers it.
type envelope struct {
	Type       string          `json:"type"`
	EnvelopeID string          `json:"envelope_id"`
	Reason     string          `json:"reason"`
	Payload    json.RawMessage `json:"payload"`
}

// callback is an events_api envelope's payload.
type callback struct {
	EventID        string `json:"event_id"`
	APIAppID       string `json:"api_app_id"`
	Authorizations []struct {
		UserID string `json:"user_id"`
		IsBot  bool   `json:"is_bot"`
	} `json:"authorizations"`
	Event struct {
		Type        string `json:"type"`
		Subtype     string `json:"subtype"`
		ChannelType string `json:"channel_type"`
		Channel     string `json:"channel"`
		User        string `json:"user"`
		BotID       string `json:"bot_id"`
		AppID       string `json:"app_id"`
		Text        string `json:"text"`
		TS          string `json:"ts"`
		ThreadTS    string `json:"thread_ts"`
	} `json:"event"`
}

func (cb callback) event() app.Event {
	e := app.Event{
		ID: cb.EventID, Type: cb.Event.Type, Subtype: cb.Event.Subtype, ChannelType: cb.Event.ChannelType,
		Channel: cb.Event.Channel, User: cb.Event.User, BotID: cb.Event.BotID, AppID: cb.Event.AppID,
		Text: cb.Event.Text, TS: cb.Event.TS, ThreadTS: cb.Event.ThreadTS, SelfApp: cb.APIAppID,
	}
	for _, a := range cb.Authorizations {
		if a.IsBot {
			e.Self = a.UserID
			break
		}
	}
	return e
}

// Listen holds a Socket Mode connection until ctx ends, handing each event to
// handle on its own goroutine once its envelope is acknowledged, so a slow
// draft never delays an acknowledgement. A connection Slack ends, or one that
// fails, is reopened: at once after Slack's "disconnect", else after a wait
// that doubles to a minute. It returns once every handle has.
func (c *Client) Listen(ctx context.Context, handle func(context.Context, app.Event)) {
	var running sync.WaitGroup
	defer running.Wait()
	wait := c.retry
	for ctx.Err() == nil {
		refreshed, err := c.connect(ctx, &running, handle)
		switch {
		case ctx.Err() != nil:
			return
		case refreshed:
			wait = c.retry
			continue
		case err != nil:
			slog.WarnContext(ctx, "slack: the socket failed; reconnecting", "err", err, "in", wait)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(2*wait, maxRetry)
	}
}

// connect opens one socket and reads it until it ends, answering whether
// Slack asked for a fresh one.
func (c *Client) connect(ctx context.Context, running *sync.WaitGroup, handle func(context.Context, app.Event)) (bool, error) {
	opened, err := c.post(ctx, c.app, openPath, struct{}{})
	if err != nil {
		return false, err
	}
	conn, resp, err := websocket.Dial(ctx, opened.URL, &websocket.DialOptions{HTTPClient: c.http})
	// The handshake's body: nil once upgraded, a copy of a refusal's first
	// kilobyte otherwise, so closing it closes no socket.
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return false, fmt.Errorf("slack: dial the socket: %w", err)
	}
	defer func() { _ = conn.CloseNow() }()
	conn.SetReadLimit(readLimit)

	for {
		_, raw, err := conn.Read(ctx)
		if err != nil {
			return false, fmt.Errorf("slack: read the socket: %w", err)
		}
		var env envelope
		if err := json.Unmarshal(raw, &env); err != nil {
			slog.WarnContext(ctx, "slack: a socket message that is not JSON", "err", err)
			continue
		}
		if env.EnvelopeID != "" {
			ack, _ := json.Marshal(map[string]string{"envelope_id": env.EnvelopeID})
			if err := conn.Write(ctx, websocket.MessageText, ack); err != nil {
				return false, fmt.Errorf("slack: acknowledge: %w", err)
			}
		}
		switch env.Type {
		case "disconnect":
			_ = conn.Close(websocket.StatusNormalClosure, "")
			if env.Reason == "link_disabled" {
				return false, errors.New("slack: Socket Mode is turned off for the app")
			}
			return true, nil
		case "events_api":
			var cb callback
			if err := json.Unmarshal(env.Payload, &cb); err != nil {
				slog.WarnContext(ctx, "slack: an event that will not read", "err", err)
				continue
			}
			running.Add(1)
			go func() {
				defer running.Done()
				handle(ctx, cb.event())
			}()
		}
	}
}
