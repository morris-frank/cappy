package hubspot_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/hubspot"
	"github.com/morris-frank/cappy/internal/platform/httpx"
)

// TestTheLastPageEchoesTheCursorItWasAskedWith is the live portal's actual
// end-of-pages signal, and it is not an absent paging block.
//
// Measured on the first real sweep: an inbox of 2,788 threads pages 28 times at
// 100 a page, then answers with the remaining 88 and a paging.next.after equal
// to the cursor that request carried. Read as a repeat, that aborted the whole
// sweep with "paging cursor repeated" and captured nothing. Read as the end, the
// capture is complete. A cursor handed out *earlier* in the run is still a cycle
// and still aborts, which the second case holds.
func TestTheLastPageEchoesTheCursorItWasAskedWith(t *testing.T) {
	t.Parallel()

	// Three pages, so "the cursor just used" and "a cursor used earlier" are
	// different values. The third page is the last one, and what it answers with
	// is the whole question.
	for _, tc := range []struct {
		name          string
		lastPageAfter string
		wantThreads   int
		wantErr       bool
	}{
		{
			name:          "an echo of the cursor just used ends the sweep",
			lastPageAfter: "c2",
			wantThreads:   3,
		},
		{
			name:          "a cursor from earlier in the run is still a cycle",
			lastPageAfter: "c1",
			wantErr:       true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var served int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")

				// One message per thread, so a thread that arrives is a thread
				// that could be captured.
				if strings.HasSuffix(r.URL.Path, "/messages") {
					_, _ = fmt.Fprint(w, `{"results":[{"id":"m1","type":"MESSAGE",`+
						`"createdAt":"2026-08-01T00:00:00Z","text":"hello"}]}`)
					return
				}
				if r.URL.Query().Get("archived") == "true" {
					_, _ = fmt.Fprint(w, `{"results":[]}`)
					return
				}

				asked := r.URL.Query().Get("after")
				served++
				var next string
				switch asked {
				case "":
					next = "c1"
				case "c1":
					next = "c2"
				default:
					next = tc.lastPageAfter
				}
				_, _ = fmt.Fprintf(w, `{"results":[{"id":"t%d",`+
					`"latestMessageTimestamp":"2026-08-01T00:00:00Z"}],`+
					`"paging":{"next":{"after":%q}}}`, served, next)
			}))
			t.Cleanup(server.Close)

			connector := hubspot.New(hubspot.NewClient("test-token",
				hubspot.WithBaseURL(server.URL),
				hubspot.WithHTTPClient(httpx.New(httpx.WithRetry(3, time.Millisecond))),
			))

			sweep, err := connector.Collect(context.Background(), time.Time{})
			if tc.wantErr {
				if err == nil {
					t.Fatal("Collect returned no error; a cursor from earlier in the run is a cycle and must abort")
				}
				if !strings.Contains(err.Error(), "paging cursor repeated") {
					t.Errorf("Collect failed with %v, want the cursor-repeat abort", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Collect: %v", err)
			}
			if sweep.Threads != tc.wantThreads {
				t.Errorf("read %d threads, want %d: the echoing last page counts", sweep.Threads, tc.wantThreads)
			}
		})
	}
}
