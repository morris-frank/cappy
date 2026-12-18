package console

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/morris-frank/cappy/internal/gen/contract/consoleresult"
)

// resultVersion is the envelope's version. The payload under Data versions
// itself where it needs to; this number is about the four fields around it.
const resultVersion = 1

// Status is how completely an operation did what it set out to do.
type Status string

const (
	// StatusOK is everything the operation set out to do.
	StatusOK Status = Status(consoleresult.ConsoleResultStatusOk)
	// StatusPartial is a completed run that lost some of its work — a
	// throttled account, a source that answered for one organizer and not
	// another. It is not a failure: what succeeded is kept and reported,
	// and the exit code stays 0, because failing the whole run for one
	// throttled account trains an operator to ignore exit codes.
	StatusPartial Status = Status(consoleresult.ConsoleResultStatusPartial)
)

// Result is what an operation hands back to whichever surface asked for it: the
// operation's name, how it went, one line for a human, and the operation's own
// payload.
//
// It is the shape schemas/console-result.schema.json describes, and it is
// written through the generated binding rather than beside it, so the object on
// stdout is the object the schema promises. There is no failure status: the
// interaction contract has a command return its error rather than print one, so
// a failed operation leaves through the error path and never reaches here.
type Result struct {
	// Operation is the catalogue name — the operation's own name, not the
	// verb the surface used to reach it.
	Operation string
	Status    Status
	// Summary is one line, already phrased and counted for a human.
	Summary string
	// Data is the operation's own result object, or nil for an operation
	// whose whole result is its summary. It is marshalled with its own JSON
	// tags, so a payload keeps the field names and omissions it declares.
	Data any
}

// Envelope maps a Result onto the generated interchange type. It is the one
// place the two shapes meet, so a schema change lands here and nowhere else.
func (r Result) Envelope() (consoleresult.ConsoleResult, error) {
	switch {
	case r.Operation == "":
		return consoleresult.ConsoleResult{}, fmt.Errorf("console: a result names no operation")
	case r.Summary == "":
		return consoleresult.ConsoleResult{}, fmt.Errorf("console: result for %q has no summary", r.Operation)
	case r.Status != StatusOK && r.Status != StatusPartial:
		return consoleresult.ConsoleResult{}, fmt.Errorf("console: result for %q has status %q, which the schema does not carry", r.Operation, r.Status)
	}

	envelope := consoleresult.ConsoleResult{
		SchemaVersion: resultVersion,
		Operation:     r.Operation,
		Status:        consoleresult.ConsoleResultStatus(r.Status),
		Summary:       r.Summary,
	}

	if r.Data == nil {
		return envelope, nil
	}

	// The payload is marshalled with its own tags and read back as the
	// unconstrained object the schema declares. The detour is deliberate: it
	// keeps each operation's payload a typed struct at its own boundary
	// while the envelope stays exactly what the schema says it is.
	raw, err := json.Marshal(r.Data)
	if err != nil {
		return consoleresult.ConsoleResult{}, fmt.Errorf("console: marshal %s payload: %w", r.Operation, err)
	}
	if err := json.Unmarshal(raw, &envelope.Data); err != nil {
		return consoleresult.ConsoleResult{}, fmt.Errorf("console: %s payload is not a JSON object: %w", r.Operation, err)
	}
	return envelope, nil
}

// WriteJSON writes the result to w as one indented JSON object followed by a
// newline — the whole of stdout for an operation invoked with --json.
func (r Result) WriteJSON(w io.Writer) error {
	envelope, err := r.Envelope()
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(envelope); err != nil {
		return fmt.Errorf("write result: %w", err)
	}
	return nil
}
