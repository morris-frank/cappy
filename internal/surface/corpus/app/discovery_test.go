package app

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func discover(t *testing.T, handler http.Handler, reader, target string) (int, DiscoveryResult) {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)
	if reader != "" {
		req.Header.Set("X-Test-Reader", reader)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var result DiscoveryResult
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatalf("%s answered %s: %v", target, rec.Body, err)
		}
	}
	return rec.Code, result
}

func discoveryHandler(t *testing.T) http.Handler {
	t.Helper()
	return discoveryHandlerOver(t, dashboard)
}

func discoveryHandlerOver(t *testing.T, corpus Corpus) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+DiscoveryPath, NewAnswers(corpus, nil).Discovery())
	return Identified(mux, headerIdentifier{}, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
}

// Each field lists the distinct values of the documents its reader may read,
// and nobody else's: ada sees bo, who sat in her meetings, and neither cy nor
// the zoom source of the board meeting only cy attended.
func TestDiscoveryListsEachFieldsValuesOverOnlyWhatTheReaderMayRead(t *testing.T) {
	handler := discoveryHandler(t)
	status, got := discover(t, handler, "ada@acme.example", DiscoveryPath)
	want := map[string][]string{
		"kind":        {"meetings"},
		"participant": {"ada@acme.example", "bo@acme.example"},
		"source":      {"onedrive", "teams"},
	}
	if status != http.StatusOK || got.Scope != ScopeReadable || !reflect.DeepEqual(got.Fields, want) {
		t.Errorf("ada's discovery = %d %+v, want %v in the readable scope", status, got, want)
	}
	if _, cy := discover(t, handler, "cy@acme.example", DiscoveryPath); !reflect.DeepEqual(cy.Fields["participant"], []string{"cy@acme.example"}) {
		t.Errorf("cy's participants = %v, want cy alone", cy.Fields["participant"])
	}
	if _, nobody := discover(t, handler, "dee@acme.example", DiscoveryPath); nobody.Fields["participant"] == nil || len(nobody.Fields["participant"]) != 0 {
		t.Errorf("a reader on no meeting got participants %#v, want an empty list", nobody.Fields["participant"])
	}
}

// A partial value is matched against one field as the filter grammar
// matches it; a field the corpus does not offer, or a value naming none, is
// refused rather than answered empty.
func TestDiscoveryMatchesAPartialValueWithTheGrammarsMatch(t *testing.T) {
	handler := discoveryHandler(t)
	status, got := discover(t, handler, "ada@acme.example", DiscoveryPath+"?field=participant&value=BO")
	if want := map[string][]string{"participant": {"bo@acme.example"}}; status != http.StatusOK || !reflect.DeepEqual(got.Fields, want) {
		t.Errorf("participant:BO = %d %v, want %v", status, got.Fields, want)
	}
	if _, got := discover(t, handler, "ada@acme.example", DiscoveryPath+"?field=source&value=zm"); len(got.Fields["source"]) != 0 {
		t.Errorf("source:zm suggested %v to ada, who may read no zoom meeting", got.Fields["source"])
	}
	for _, target := range []string{DiscoveryPath + "?field=colour", DiscoveryPath + "?value=bo"} {
		if status, _ := discover(t, handler, "ada@acme.example", target); status != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", target, status)
		}
	}
}

func TestDiscoveryRefusesAnUnidentifiedRequest(t *testing.T) {
	if status, _ := discover(t, discoveryHandler(t), "", DiscoveryPath); status != http.StatusUnauthorized {
		t.Errorf("an unidentified discovery = %d, want 401", status)
	}
}
