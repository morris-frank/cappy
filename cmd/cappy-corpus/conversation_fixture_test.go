package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
)

// storeConversation takes custody of one message the way a sweep would, so the
// command under test reads captures cappy wrote rather than fixtures written
// to suit it.
func storeConversation(t *testing.T, root string, kind intakedomain.SourceKind, locator, body string, opts ...func(*intakedomain.Association)) string {
	t.Helper()
	return storeConversationIn(t, localfs.New(root), kind, locator, body, opts...)
}

// storeConversationIn is storeConversation into any store: hosted custody's
// bucket too.
func storeConversationIn(t *testing.T, store objectstore.Store, kind intakedomain.SourceKind, locator, body string, opts ...func(*intakedomain.Association)) string {
	t.Helper()

	association := intakedomain.Association{
		SeriesKey:           "C0TRIALS",
		OccurredAt:          time.Date(2026, 8, 4, 9, 30, 0, 0, time.UTC),
		OccurredAtSource:    intakedomain.DateSourceProvided,
		OccurredAtPrecision: intakedomain.DatePrecisionDateTime,
		Participants: []intakedomain.Participant{
			{DisplayName: "Ada Lovelace", Handle: "ada", Role: "sender"},
		},
	}
	for _, opt := range opts {
		opt(&association)
	}

	result, err := artifactstore.New(store, nil).Put(context.Background(), artifactstore.Request{
		IntakeID:     intakedomain.IntakeID("019fda81-83cf-72d1-bd4a-f55b6715f8a" + locator[len(locator)-1:]),
		RunID:        "019fda81-83cf-72d1-bd4a-f55b6715f8ae",
		Source:       intakedomain.Source{Kind: kind, Locator: locator},
		ArtifactKind: "message",
		MediaType:    "application/json",
		CapturedAt:   time.Date(2026, 8, 4, 10, 0, 0, 0, time.UTC),
		Association:  association,
		Body:         strings.NewReader(body),
	})
	if err != nil {
		t.Fatalf("Put() error = %v", err)
	}
	return result.Key
}
