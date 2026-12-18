package contract_test

import (
	"encoding/json"
	"testing"
	"time"

	gen "github.com/morris-frank/cappy/internal/gen/contract/meeting"
	"github.com/morris-frank/cappy/internal/meeting/contract"
	"github.com/morris-frank/cappy/internal/meeting/domain"
)

// A meeting an operator dated is one the document can hold: the
// date rests on the assertion, and the date override is named beside it.
func TestAnAssertedDateRoundTripsThroughTheDocument(t *testing.T) {
	original := meeting()
	original.OccurredAt, original.DateSource, original.DatePrecision = time.Time{}, domain.DateSourceAsserted, domain.DatePrecisionDate
	original.Overrides = []domain.AppliedOverride{{Hash: "sha256:" + zeros(63) + "1", Kind: domain.OverrideDate, Reason: "the takeout's file says 6 Jul, and that was 2025"}}

	encoded, err := json.Marshal(contract.ToDocument(original))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var document gen.MeetingDocument
	if err := json.Unmarshal(encoded, &document); err != nil {
		t.Fatalf("unmarshal: %v; document = %s", err, encoded)
	}
	back, err := contract.FromDocument(document)
	if err != nil {
		t.Fatalf("FromDocument() error = %v", err)
	}
	if back.DateSource != domain.DateSourceAsserted || len(back.Overrides) != 1 || back.Overrides[0].Kind != domain.OverrideDate {
		t.Fatalf("read back %q, %+v; want the asserted date and its override", back.DateSource, back.Overrides)
	}
}
