package rvo_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/grant/adapter/rvo"
	"github.com/morris-frank/cappy/internal/platform/httpx"
)

func TestOpenPagesUntilEmptyAndLeavesDatesUnknown(t *testing.T) {
	pages := map[string]string{
		"0": `[{"id":"a1","title":"Invented scheme","intro":"Subsidie voor bodemonderzoek.","subjects":["Landbouw"],"sectors":["Agrarisch"],"tags":["Bodem"],"subsidies":["Regeling X"],"url":"/subsidies-financiering/x"}]`,
		"1": `[{"id":"b2","title":"Second scheme","intro":"Water.","url":"/subsidies-financiering/y"}]`,
		"2": `[]`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/opendata/subsidies" {
			t.Errorf("path %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(pages[r.URL.Query().Get("page")]))
	}))
	defer srv.Close()
	calls, err := rvo.New(httpx.New(), srv.URL).Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 {
		t.Fatalf("calls = %d, want 2", len(calls))
	}
	c := calls[0]
	if c.ID != "a1" || c.Funder != "RVO" || c.Programme != "Regeling X" || c.URL != "https://www.rvo.nl/subsidies-financiering/x" {
		t.Errorf("call = %+v", c)
	}
	for _, w := range []string{"bodemonderzoek", "Landbouw", "Agrarisch", "Bodem"} {
		if !strings.Contains(c.Topic, w) {
			t.Errorf("topic %q lacks %q", c.Topic, w)
		}
	}
	if !c.Deadline.IsZero() || !c.Opens.IsZero() {
		t.Errorf("dates %v %v, want unknown: the dataset carries none", c.Opens, c.Deadline)
	}
}
