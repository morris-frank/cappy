package app

import (
	"bytes"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"testing"
)

// filed is a corpus of three meetings: ada's Granular filing joined to its
// Teams call, her plain Teams standup, and a Granular filing only cy attended.
var filed = rosteredCorpus{docs: []Document{
	granularMeeting("joined", "sha256:aa", []string{"local-file", "teams"}, "ada@acme.example"),
	meeting("standup", "sha256:bb", "teams", "2026-10-01", "ada@acme.example"),
	granularMeeting("board", "sha256:cc", []string{"local-file"}, "cy@acme.example"),
}}

func granularMeeting(title, locator string, sources []string, participants ...string) Document {
	doc := meeting(title, locator, sources[0], "2026-10-27", participants...)
	doc.Metadata.Sources, doc.Metadata.Origin = sources, OriginGranular
	return doc
}

// A meeting's recorded origin is a source the line narrows by, beside the
// source it was captured from: source:granular keeps a Granular filing joined
// to its Teams call, and source:teams keeps it too.
func TestSourceGranularNarrowsToMeetingsAFilerRecordedAsGranulars(t *testing.T) {
	page := NewPage(NewAnswers(filed, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	for query, want := range map[string][]string{
		"soil source:granular":  {"joined"},
		"soil -source:granular": {"standup"},
		"soil source:teams":     {"joined", "standup"},
	} {
		if got := drawn(getAs(t, page, "ada@acme.example", line(query)).Body.String(), "joined", "standup", "board"); !slices.Equal(got, want) {
			t.Errorf("%q draws %v, want %v", query, got, want)
		}
	}
}

// granular is offered as a source only to a reader who may read a meeting
// labelled so: bo, on none of them, is offered no source at all.
func TestDiscoveryOffersGranularOnlyOverMeetingsTheReaderMayRead(t *testing.T) {
	handler := discoveryHandlerOver(t, filed)
	if _, got := discover(t, handler, "ada@acme.example", DiscoveryPath); !reflect.DeepEqual(got.Fields["source"], []string{"granular", "local-file", "teams"}) {
		t.Errorf("ada's sources = %v, want granular beside her meetings' own", got.Fields["source"])
	}
	if _, got := discover(t, handler, "ada@acme.example", DiscoveryPath+"?field=source&value=gran"); !reflect.DeepEqual(got.Fields["source"], []string{"granular"}) {
		t.Errorf("ada's source:gran = %v, want granular", got.Fields["source"])
	}
	if status, got := discover(t, handler, "bo@acme.example", DiscoveryPath+"?field=source&value=gran"); status != http.StatusOK || len(got.Fields["source"]) != 0 {
		t.Errorf("bo's source:gran = %d %v, want nothing: bo may read no Granular filing", status, got.Fields["source"])
	}
}
