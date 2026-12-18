package domain_test

import (
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/domain"
)

// Each row is handed every message said in its thread, oldest first, and a
// row said in no thread keeps what it had.
func TestThreadedHandsEachRowItsThreadInOrder(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 8, 6, 9, 0, 0, 0, time.UTC)
	reply := domain.Message{Key: "b", Text: "reply", At: at.Add(time.Minute)}
	parent := domain.Message{Key: "a", Text: "parent", At: at}
	rows := []domain.CaptureRow{{Key: "b"}, {Key: "a"}, {Key: "doc", Unread: "kept"}}
	domain.Threaded(rows, []domain.Said{{Message: reply, Thread: "t1"}, {Message: parent, Thread: "t1"}, {}})
	for _, i := range []int{0, 1} {
		if got := rows[i].Thread; len(got) != 2 || got[0].Key != "a" || got[1].Key != "b" {
			t.Errorf("row %s's thread = %+v, want a then b", rows[i].Key, got)
		}
	}
	if rows[2].Thread != nil || rows[2].Unread != "kept" {
		t.Errorf("a row in no thread became %+v", rows[2])
	}
}
