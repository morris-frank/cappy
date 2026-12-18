package app_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/secrets"
)

type tokenStore struct {
	put     map[string]secrets.Value
	deleted []string
}

func (s *tokenStore) Put(_ context.Context, id string, v secrets.Value) error {
	if s.put == nil {
		s.put = map[string]secrets.Value{}
	}
	s.put[id] = v
	return nil
}

func (s *tokenStore) Delete(_ context.Context, id string) error {
	s.deleted = append(s.deleted, id)
	delete(s.put, id)
	return nil
}

var putAt = time.Date(2026, 10, 11, 9, 30, 0, 0, time.UTC)

func (s *tokenStore) Created(_ context.Context, id string) (time.Time, error) {
	if _, ok := s.put[id]; !ok {
		return time.Time{}, secrets.ErrNotFound
	}
	return putAt, nil
}

// captureLogs sends every slog record to the returned buffer for the test.
func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func TestSetClaudeTokenRefusesAMalformedTokenAndWritesNothing(t *testing.T) {
	logs := captureLogs(t)
	store := &tokenStore{}
	const malformed = "sk-ant-api03-not-an-oauth-token-at-all"

	err := app.SetClaudeToken(t.Context(), store, "a.b@acme.example", malformed)
	if !errors.Is(err, domain.ErrNotAClaudeToken) {
		t.Fatalf("SetClaudeToken = %v, want ErrNotAClaudeToken", err)
	}
	if len(store.put) != 0 {
		t.Errorf("wrote %d secrets, want none for a malformed token", len(store.put))
	}
	if strings.Contains(err.Error(), malformed) || strings.Contains(logs.String(), malformed) {
		t.Error("the refused token reached an error or a log record")
	}
}

func TestSetClaudeTokenKeepsItUnderTheOwnersSecretAndLogsNoValue(t *testing.T) {
	logs := captureLogs(t)
	store := &tokenStore{}
	token := "sk-ant-oat01-" + strings.Repeat("x", 40)

	if err := app.SetClaudeToken(t.Context(), store, "A.B@Acme.example", secrets.Value(token)); err != nil {
		t.Fatalf("SetClaudeToken: %v", err)
	}
	if got := store.put["mario-worker-claude-token-a_2eb_40acme_2eexample"]; string(got) != token {
		t.Errorf("held %v, want the token under the owner's secret id", store.put)
	}
	if logs.Len() == 0 || strings.Contains(logs.String(), token) {
		t.Errorf("logs = %q, want a record without the token", logs.String())
	}

	if err := app.DeleteClaudeToken(t.Context(), store, "a.b@acme.example"); err != nil {
		t.Fatalf("DeleteClaudeToken: %v", err)
	}
	if len(store.deleted) != 1 || store.deleted[0] != "mario-worker-claude-token-a_2eb_40acme_2eexample" {
		t.Errorf("deleted %v, want the same owner's secret", store.deleted)
	}
}

func TestShowClaudeTokenSaysWhetherAndSinceWhenAndNoValue(t *testing.T) {
	store := &tokenStore{}
	if got, err := app.ShowClaudeToken(t.Context(), store, "a.b@acme.example"); err != nil || got.Stored {
		t.Fatalf("ShowClaudeToken before any = %+v, %v, want none stored", got, err)
	}
	if err := app.SetClaudeToken(t.Context(), store, "a.b@acme.example", secrets.Value("sk-ant-oat01-"+strings.Repeat("x", 40))); err != nil {
		t.Fatal(err)
	}
	if got, err := app.ShowClaudeToken(t.Context(), store, "A.B@acme.example"); err != nil || !got.Stored || !got.Since.Equal(putAt) {
		t.Errorf("ShowClaudeToken = %+v, %v, want stored since the version's time", got, err)
	}
	if got, _ := app.ShowClaudeToken(t.Context(), store, "c.d@acme.example"); got.Stored {
		t.Error("another owner was answered as keeping a token")
	}
}
