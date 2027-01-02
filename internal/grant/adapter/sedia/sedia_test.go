package sedia_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/grant/adapter/sedia"
	"github.com/morris-frank/cappy/internal/platform/httpx"
)

// Invented records in the portal search API's shape: every metadata value a list.
func page(n int) map[string]any {
	topic := map[string]any{
		"type": []string{"1"}, "identifier": []string{"HORIZON-CL6-2027-XX-01"},
		"title": []string{"Invented rivers topic"}, "frameworkProgramme": []string{"43108390"},
		"descriptionByte": []string{"<p>Expected Outcome:</p><p>Better <b>river</b> &amp; lake monitoring.</p>"},
		"keywords":        []string{"Hydrology"}, "tags": []string{"Water"},
		"startDate":      []string{"2027-02-04T00:00:00.000+0000"},
		"deadlineDate":   []string{"2027-04-08T00:00:00.000+0000", "2027-09-14T00:00:00.000+0000"},
		"typesOfAction":  []string{"HORIZON  Research and Innovation Actions"},
		"budgetOverview": []string{`{"budgetTopicActionMap":{"1":[{"action":"HORIZON-CL6-2027-XX-01 - HORIZON-RIA","budgetYearMap":{"2027":"7000000"}},{"action":"HORIZON-CL6-2027-XX-02 - HORIZON-RIA","budgetYearMap":{"2027":"9"}}]}}`},
		"url":            []string{"https://example.org/data/HORIZON-CL6-2027-XX-01.json"},
	}
	cascade := map[string]any{
		"type": []string{"8"}, "identifier": []string{"DIGITAL-2026-YY"}, "callTitle": []string{"Invented open call for SMEs"},
		"frameworkProgramme": []string{"43152860"}, "furtherInformation": []string{"<p>Drones for farms.</p>"},
		"deadlineDate": []string{"2027-05-01T22:59:00.000+0000"}, "budget": []string{"2000000"},
		"url": []string{"https://example.org/competitive-calls-cs/1"},
	}
	results := []any{}
	if n == 1 {
		results = []any{map[string]any{"metadata": topic}}
	} else if n == 2 {
		results = []any{map[string]any{"metadata": cascade}}
	}
	return map[string]any{"totalResults": 2, "results": results}
}

func TestOpenPagesAndNormalises(t *testing.T) {
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Query().Get("apiKey") != "SEDIA" {
			t.Errorf("request %s %s", r.Method, r.URL)
		}
		raw, _ := io.ReadAll(r.Body)
		queries = append(queries, string(raw))
		n := 1
		if r.URL.Query().Get("pageNumber") == "2" {
			n = 2
		}
		_ = json.NewEncoder(w).Encode(page(n))
	}))
	defer srv.Close()
	calls, err := sedia.New(httpx.New(), srv.URL).Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(queries) != 2 || !strings.Contains(queries[0], "31094502") || !strings.Contains(queries[0], "43252405") {
		t.Fatalf("queries = %v, want two pages asking for open LIFE, Horizon and Digital calls", queries)
	}
	if len(calls) != 2 {
		t.Fatalf("calls = %d, want 2", len(calls))
	}
	c := calls[0]
	if c.ID != "HORIZON-CL6-2027-XX-01" || c.Programme != "Horizon Europe" || c.Funder != "European Commission" {
		t.Errorf("call = %+v", c)
	}
	if !strings.Contains(c.Topic, "Better river & lake monitoring.") || !strings.Contains(c.Topic, "Hydrology") || strings.Contains(c.Topic, "<") {
		t.Errorf("topic = %q", c.Topic)
	}
	if c.Deadline.Format("2006-01-02") != "2027-04-08" || c.Opens.Format("2006-01-02") != "2027-02-04" {
		t.Errorf("dates = %v %v, want the first stage's deadline", c.Opens, c.Deadline)
	}
	if c.Budget != "EUR 7000000" || c.Action != "HORIZON Research and Innovation Actions" {
		t.Errorf("budget, action = %q, %q", c.Budget, c.Action)
	}
	if c.URL != "https://ec.europa.eu/info/funding-tenders/opportunities/portal/screen/opportunities/topic-details/HORIZON-CL6-2027-XX-01" {
		t.Errorf("url = %s", c.URL)
	}
	d := calls[1]
	if d.Title != "Invented open call for SMEs" || d.Programme != "Digital Europe" || d.Budget != "EUR 2000000" || d.URL != "https://example.org/competitive-calls-cs/1" || !strings.Contains(d.Topic, "Drones") {
		t.Errorf("cascade call = %+v", d)
	}
}
