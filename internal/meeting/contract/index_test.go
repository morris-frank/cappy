package contract_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/meeting/contract"
	"github.com/morris-frank/cappy/internal/meeting/domain"
)

// documentHash is the shape a stored document's name has. Not a real digest, so
// a failure message stays readable.
const documentHash = "sha256:" + "1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a"

func encode(t *testing.T, document any) []byte {
	t.Helper()
	data, err := json.Marshal(document)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return data
}

// The reader is wider than the writer, and this is the version it is wider for.
func TestDecodeReadsAVersionOneDocument(t *testing.T) {
	document := contract.ToDocument(meeting())
	document.SchemaVersion = 1
	document.Evidence, document.Overrides = nil, nil

	stored, err := contract.Decode(documentHash, encode(t, document))
	if err != nil {
		t.Fatalf("Decode() error = %v, want a v1 document to read", err)
	}
	if stored.Version != 1 {
		t.Errorf("Version = %d, want 1: the version is what orders two documents", stored.Version)
	}
	if stored.Hash != documentHash {
		t.Errorf("Hash = %q, want the name the store found it under", stored.Hash)
	}
	if stored.Meeting.Title != "Soil trial interpretation" {
		t.Errorf("Title = %q, want the document's own", stored.Meeting.Title)
	}
}

// The regression that widened the date enum. A quarantined meeting has no date,
// so it has no date source and no precision either — and every quarantined
// document cappy had written was one it could not read back, because the empty
// string it wrote failed the document's own enum on the way in. Found by the
// index, which is the first thing to read a document back.
func TestDecodeReadsAQuarantinedDocument(t *testing.T) {
	quarantined := meeting()
	quarantined.Date, quarantined.OccurredAt = "", time.Time{}
	quarantined.DateSource, quarantined.DatePrecision = "", ""

	data := encode(t, contract.ToDocument(quarantined))

	stored, err := contract.Decode(documentHash, data)
	if err != nil {
		t.Fatalf("Decode() error = %v; document = %s", err, data)
	}
	if !stored.Meeting.Quarantined() {
		t.Error("the document came back with a date it never had")
	}
	if stored.Meeting.Status() != domain.StatusQuarantined {
		t.Errorf("Status() = %q, want quarantined", stored.Meeting.Status())
	}
}

// A document with no parts is a meeting resting on nothing, and every version of
// the schema has required at least one. The lenient read is what makes checking
// it here necessary.
func TestDecodeRefusesADocumentWithNothingUnderIt(t *testing.T) {
	for _, broken := range []struct {
		name  string
		strip func(map[string]any)
	}{
		{"no parts", func(document map[string]any) { document["parts"] = []any{} }},
		{"no sources", func(document map[string]any) { document["sources"] = []any{} }},
	} {
		t.Run(broken.name, func(t *testing.T) {
			var document map[string]any
			if err := json.Unmarshal(encode(t, contract.ToDocument(meeting())), &document); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			broken.strip(document)

			if _, err := contract.Decode(documentHash, encode(t, document)); err == nil {
				t.Error("Decode() error = nil, want a refusal")
			}
		})
	}
}

func TestDecodeRefusesAFutureVersion(t *testing.T) {
	document := contract.ToDocument(meeting())
	document.SchemaVersion = contract.SchemaVersion + 1

	if _, err := contract.Decode(documentHash, encode(t, document)); err == nil {
		t.Error("Decode() error = nil, want a refusal to read a version this build has not seen")
	}
}

// The nested checks the lenient read keeps. Skipping the writer's own gate must
// not skip an enum or a required field inside an object, because those are what
// keep a hand-edited document from reaching the index as a valid one.
func TestDecodeStillChecksWhatIsInsideADocument(t *testing.T) {
	var document map[string]any
	if err := json.Unmarshal(encode(t, contract.ToDocument(meeting())), &document); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	parts, ok := document["parts"].([]any)
	if !ok || len(parts) == 0 {
		t.Fatalf("parts = %v, want at least one", document["parts"])
	}
	part, ok := parts[0].(map[string]any)
	if !ok {
		t.Fatalf("part = %v, want an object", parts[0])
	}
	part["kind"] = "minutes"

	if _, err := contract.Decode(documentHash, encode(t, document)); err == nil {
		t.Error("Decode() error = nil, want the part's own enum to refuse it")
	}
}

// A meeting `capture pull jamie` assembled names jamie as its source, and the
// serve must read it back: twelve were held and left out on 2026-10-31.
func TestAJamieMeetingDecodes(t *testing.T) {
	jamie := meeting()
	jamie.Sources = []string{"jamie"}

	data, err := json.Marshal(contract.ToDocument(jamie))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := contract.Decode(documentHash, data); err != nil {
		t.Fatalf("Decode() error = %v", err)
	}
}
