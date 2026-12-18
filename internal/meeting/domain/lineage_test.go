package domain_test

import (
	"testing"

	"github.com/morris-frank/cappy/internal/meeting/domain"
)

func storedDoc(hash string, parts ...string) domain.StoredMeeting {
	m := domain.Meeting{}
	for _, p := range parts {
		m.Parts = append(m.Parts, domain.Part{ContentHash: p})
	}
	return domain.StoredMeeting{Hash: hash, Meeting: m}
}

// From one document, every assembly sharing a part joins, and through a
// merged Teams part the documents citing it; an unrelated one stays.
func TestLineageReachesEveryAssemblyAndEveryMergedPart(t *testing.T) {
	docs := []domain.StoredMeeting{
		storedDoc("doc-teams-only", "teams"),
		storedDoc("doc-new", "jamie", "teams"),
		storedDoc("doc-old", "jamie"),
		storedDoc("other", "unrelated"),
	}
	got, parts := domain.Lineage(docs, []string{"doc-old"})
	if len(got) != 3 || len(parts) != 2 {
		t.Fatalf("lineage = %d documents, %d parts, want 3 and 2", len(got), len(parts))
	}
	for _, d := range got {
		if d.Hash == "other" {
			t.Fatal("an unrelated document joined")
		}
	}
}
