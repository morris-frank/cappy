package console_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/gen/contract/consoleresult"
	"github.com/morris-frank/cappy/internal/platform/console"
)

// meetingsPayload stands in for an operation's own result object: a typed
// struct with its own tags and its own omissions, which is what the envelope
// has to carry without flattening.
type meetingsPayload struct {
	Meetings  int      `json:"meetings"`
	Published []string `json:"published"`
	Reason    string   `json:"reason,omitempty"`
}

func TestWriteJSONIsReadableAsTheGeneratedEnvelope(t *testing.T) {
	result := console.Result{
		Operation: "meetings",
		Status:    console.StatusOK,
		Summary:   "1 meeting, 1 note published",
		Data:      meetingsPayload{Meetings: 1, Published: []string{"/vault/meetings/2026-08-04 trial.md"}},
	}

	var out bytes.Buffer
	if err := result.WriteJSON(&out); err != nil {
		t.Fatalf("WriteJSON() error = %v, want nil", err)
	}

	// Decoded through the generated binding, which is what makes this a
	// contract test rather than a round trip of this package's own opinion:
	// the generated UnmarshalJSON enforces the required fields, the version
	// const and the status enum.
	var envelope consoleresult.ConsoleResult
	if err := json.Unmarshal(out.Bytes(), &envelope); err != nil {
		t.Fatalf("decode as ConsoleResult: %v; wrote %s", err, out.String())
	}
	if envelope.SchemaVersion != 1 {
		t.Errorf("schemaVersion = %d, want 1", envelope.SchemaVersion)
	}
	if envelope.Operation != "meetings" {
		t.Errorf("operation = %q, want meetings", envelope.Operation)
	}
	if envelope.Status != consoleresult.ConsoleResultStatusOk {
		t.Errorf("status = %q, want ok", envelope.Status)
	}
	if envelope.Data["meetings"] != float64(1) {
		t.Errorf("data.meetings = %v, want 1: the payload's own fields must survive the envelope", envelope.Data["meetings"])
	}
	// The payload keeps its own omissions rather than gaining an empty field
	// on the way through: an empty string in the object would read as "there
	// was a reason and it was blank".
	if strings.Contains(out.String(), "reason") {
		t.Errorf("wrote %s, want no reason field for a payload that omitted it", out.String())
	}
}

func TestASummaryOnlyResultCarriesNoDataKey(t *testing.T) {
	var out bytes.Buffer
	err := console.Result{Operation: "clean", Status: console.StatusOK, Summary: "nothing running"}.WriteJSON(&out)
	if err != nil {
		t.Fatalf("WriteJSON() error = %v, want nil", err)
	}
	if strings.Contains(out.String(), "data") {
		t.Errorf("wrote %s, want no data key when the whole result is its summary", out.String())
	}
}

func TestEnvelopeRefusesAResultASurfaceCouldNotRender(t *testing.T) {
	for _, tt := range []struct {
		name string
		give console.Result
		want string
	}{
		{
			name: "no operation",
			give: console.Result{Status: console.StatusOK, Summary: "done"},
			want: "names no operation",
		},
		{
			name: "no summary",
			give: console.Result{Operation: "meetings", Status: console.StatusOK},
			want: "has no summary",
		},
		{
			// An unset status is the one that matters: a zero value would
			// otherwise reach a reader as the empty string and fail the
			// enum on the far side, where nothing knows what produced it.
			name: "a status the schema does not carry",
			give: console.Result{Operation: "meetings", Summary: "done"},
			want: "which the schema does not carry",
		},
		{
			name: "a payload that is not an object",
			give: console.Result{Operation: "meetings", Status: console.StatusOK, Summary: "done", Data: []int{1, 2}},
			want: "not a JSON object",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := tt.give.Envelope(); err == nil {
				t.Fatal("Envelope() accepted it")
			} else if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Envelope() error = %q, want it to mention %q", err, tt.want)
			}
		})
	}
}

func TestPartialIsAStatusAndNotAFailure(t *testing.T) {
	var out bytes.Buffer
	if err := (console.Result{
		Operation: "meetings",
		Status:    console.StatusPartial,
		Summary:   "2 accounts read, 1 failed",
	}).WriteJSON(&out); err != nil {
		t.Fatalf("WriteJSON() error = %v, want nil", err)
	}

	var envelope consoleresult.ConsoleResult
	if err := json.Unmarshal(out.Bytes(), &envelope); err != nil {
		t.Fatalf("decode as ConsoleResult: %v", err)
	}
	if envelope.Status != consoleresult.ConsoleResultStatusPartial {
		t.Errorf("status = %q, want partial", envelope.Status)
	}
}
