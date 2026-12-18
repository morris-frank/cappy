package adapter_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/adapter"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

// The fixture is the real usage answer in testdata/claude-usage, measured and
// written as cappy pushes it: what leaves the desk is held to the schema, and
// the spend that answer states stays behind.
func TestAMeasuredReadingIsPushedAsTheFixtureSays(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "claude-usage", "spend-capped.json"))
	if err != nil {
		t.Fatal(err)
	}
	q, err := adapter.ParseClaudeUsage(body)
	if err != nil {
		t.Fatal(err)
	}
	q.ReadAt = usageNow
	pushed, err := adapter.QuotaReadingJSON("mara@acme.example", "desk", q)
	if err != nil {
		t.Fatal(err)
	}
	sameJSON(t, fixture(t, "usage", "quota-reading.json"), pushed)
	if strings.Contains(strings.ToLower(string(pushed)), "spend") {
		t.Errorf("the pushed reading carries the spend: %s", pushed)
	}
}

func TestEveryQuotaReadingFixtureRoundTripsUnchanged(t *testing.T) {
	data := fixture(t, "usage", "quota-reading.json")
	account, q, err := adapter.ParseQuotaReading(data)
	if err != nil {
		t.Fatalf("the schema cannot hold a real reading: %v", err)
	}
	if account != "mara@acme.example" || q.Source != "desk" || !q.ReadAt.Equal(usageNow) || len(q.Windows) != 3 {
		t.Fatalf("parsed %s %+v", account, q)
	}
	back, err := adapter.QuotaReadingJSON(account, q.Source, q)
	if err != nil {
		t.Fatal(err)
	}
	sameJSON(t, data, back)
}

func TestAReadingTheSchemaRefusesIsNotParsed(t *testing.T) {
	window := `"windows":[{"name":"five_hour","kind":"session","utilization":0.1}]`
	for name, body := range map[string]string{
		"no window":       `{"account":"mara@acme.example","readAt":"2026-10-03T16:00:00Z","source":"desk","windows":[]}`,
		"no source":       `{"account":"mara@acme.example","readAt":"2026-10-03T16:00:00Z",` + window + `}`,
		"another source":  `{"account":"mara@acme.example","readAt":"2026-10-03T16:00:00Z","source":"worker",` + window + `}`,
		"a path account":  `{"account":"../x@y/z","readAt":"2026-10-03T16:00:00Z","source":"desk",` + window + `}`,
		"no reading time": `{"account":"mara@acme.example","source":"desk",` + window + `}`,
	} {
		if _, _, err := adapter.ParseQuotaReading([]byte(body)); err == nil {
			t.Errorf("%s: parsed, want refused", name)
		}
	}
}

func reading(at time.Time, used float64) domain.Quota {
	return domain.Quota{ReadAt: at, Source: "desk", Windows: []domain.QuotaWindow{
		{Name: "five_hour", Kind: domain.QuotaSession, Utilization: used, ResetsAt: at.Add(2 * time.Hour)},
	}}
}

func cachedReading(t *testing.T, cache, account string) domain.Quota {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(cache, account+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var q domain.Quota
	if err := json.Unmarshal(b, &q); err != nil {
		t.Fatal(err)
	}
	return q
}

// A pushed reading lands where cached() reads, marked as the desk's and
// stamped with the desk's ReadAt, not the worker's clock.
func TestARecordedReadingIsCachedAsTheDesks(t *testing.T) {
	cache := t.TempDir()
	src := &adapter.ClaudeUsage{Cache: cache, Now: func() time.Time { return usageNow.Add(time.Hour) }}
	kept, err := src.Record("Mara@acme.example", reading(usageNow, 0.4))
	if err != nil || !kept {
		t.Fatalf("Record = %v, %v; want kept", kept, err)
	}
	got := cachedReading(t, cache, "mara@acme.example")
	if got.Source != "desk" || !got.ReadAt.Equal(usageNow) || got.Windows[0].Utilization != 0.4 {
		t.Fatalf("cached %+v, want the desk's reading at %s", got, usageNow)
	}
}

func TestAnOlderReadingNeverReplacesANewer(t *testing.T) {
	older, newer := reading(usageNow, 0.2), reading(usageNow.Add(10*time.Minute), 0.6)
	for name, order := range map[string][]domain.Quota{"older first": {older, newer}, "newer first": {newer, older}} {
		t.Run(name, func(t *testing.T) {
			cache := t.TempDir()
			src := &adapter.ClaudeUsage{Cache: cache}
			for _, q := range order {
				if _, err := src.Record("mara@acme.example", q); err != nil {
					t.Fatal(err)
				}
			}
			if got := cachedReading(t, cache, "mara@acme.example"); !got.ReadAt.Equal(newer.ReadAt) || got.Windows[0].Utilization != 0.6 {
				t.Fatalf("cached %+v, want the newer reading", got)
			}
		})
	}
}

// The worker's own measurement, newer than the push, stands.
func TestAPushNeverReplacesTheWorkersNewerReading(t *testing.T) {
	cache := t.TempDir()
	own := reading(usageNow, 0.9)
	own.Source = ""
	b, _ := json.Marshal(own)
	if err := os.WriteFile(filepath.Join(cache, "mara@acme.example.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	src := &adapter.ClaudeUsage{Cache: cache}
	if kept, err := src.Record("mara@acme.example", reading(usageNow.Add(-time.Minute), 0.1)); err != nil || kept {
		t.Fatalf("Record = %v, %v; want the worker's newer reading kept", kept, err)
	}
	if got := cachedReading(t, cache, "mara@acme.example"); got.Source != "" || got.Windows[0].Utilization != 0.9 {
		t.Fatalf("cached %+v", got)
	}
}
