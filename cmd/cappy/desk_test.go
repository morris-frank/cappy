package main

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
)

func deskEvent(kind, data string) event {
	return event{Kind: kind, Data: json.RawMessage(data)}
}

func TestNoticeOfReadsOnlyANoticeItCanDecode(t *testing.T) {
	n, ok := noticeOf(deskEvent(surfaceapi.EventNotice,
		`{"status":"failed","title":"t","scope":"s","body":"b","session":"s1","question":"q?"}`))
	want := agentrun.Notice{
		Status: agentrun.NoticeStatus("failed"), Title: "t", Scope: "s", Body: "b",
		Resume: agentrun.Resume{Session: "s1"}, Question: agentrun.Question{Text: "q?"},
	}
	if !ok || !reflect.DeepEqual(n, want) {
		t.Fatalf("noticeOf = %+v, %v; want %+v", n, ok, want)
	}
	for _, e := range []event{
		deskEvent(surfaceapi.EventNotify, `{"title":"t"}`),
		deskEvent(surfaceapi.EventNotice, `"not an object"`),
	} {
		if _, ok := noticeOf(e); ok {
			t.Errorf("noticeOf(%s %s) read a notice", e.Kind, e.Data)
		}
	}
}

func TestNotifyOfReadsOnlyWordsInANotify(t *testing.T) {
	if text, ok := notifyOf(deskEvent(surfaceapi.EventNotify, `{"text":"lane done"}`)); !ok || text != "lane done" {
		t.Fatalf("notifyOf = %q, %v", text, ok)
	}
	for _, e := range []event{
		deskEvent(surfaceapi.EventNotice, `{"text":"x"}`),
		deskEvent(surfaceapi.EventNotify, `{"text":"  \n"}`),
		deskEvent(surfaceapi.EventNotify, `[]`),
	} {
		if _, ok := notifyOf(e); ok {
			t.Errorf("notifyOf(%s %s) read words", e.Kind, e.Data)
		}
	}
}

func TestEventLogKeepsALogEventAsASlogLine(t *testing.T) {
	var l eventLog
	l.event(deskEvent(surfaceapi.EventNotice, `{"message":"no"}`))
	l.event(deskEvent(surfaceapi.EventLog, `"not an object"`))
	l.event(deskEvent(surfaceapi.EventLog,
		`{"time":"2026-10-24T09:00:00Z","level":"INFO","message":"hello","attrs":{"k":"v"}}`))
	chunk, err := l.Tail(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunk.Lines) != 1 || chunk.Next != 1 {
		t.Fatalf("Tail = %+v; want one line", chunk)
	}
	var got map[string]string
	if err := json.Unmarshal([]byte(chunk.Lines[0]), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"time": "2026-10-24T09:00:00Z", "level": "INFO", "msg": "hello", "k": "v"}
	if len(got) != len(want) {
		t.Fatalf("line = %s; want %v", chunk.Lines[0], want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("line[%q] = %q; want %q (%s)", k, got[k], v, strings.TrimSpace(chunk.Lines[0]))
		}
	}
}
