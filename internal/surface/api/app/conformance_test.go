package app

import (
	"testing"

	"github.com/morris-frank/cappy/internal/platform/console"
)

// TestEveryAPIOperationIsRoutedAndNothingElseIs is this surface's half of the
// conformance walk, internal because the routing table is unexported: a
// check that could only see the rendered routes would be checking the
// advertisement against itself.
func TestEveryAPIOperationIsRoutedAndNothingElseIs(t *testing.T) {
	var routed []string
	for name := range (&Endpoint{}).routes() {
		routed = append(routed, name)
	}
	if err := console.Default().Conformance(console.SurfaceAPI, routed); err != nil {
		t.Error(err)
	}
}

// A row's method is its Mutating flag, so a read routed as a write — or a
// write as a read — is a defect in the table, caught here and by New.
func TestEveryRouteIsTheKindItsRowSays(t *testing.T) {
	routes := (&Endpoint{}).routes()
	for _, op := range console.Default().For(console.SurfaceAPI) {
		if err := routes[op.Name].fits(op); err != nil {
			t.Error(err)
		}
	}
}

// A batch is the row's List answered: a route taking one the row does not
// declare, or the reverse, is a body nothing validates.
func TestABatchIsRoutedExactlyWhereItsRowListsOne(t *testing.T) {
	op, _ := console.Default().Lookup("backlog-add")
	batch := (&Endpoint{}).routes()["backlog-add"]
	unlisted := op
	unlisted.Bindings = []console.Binding{{Surface: console.SurfaceAPI, Verb: "backlog-add", Shape: &console.Shape{Arity: console.ArityText, Argument: "task"}}}
	if err := batch.fits(unlisted); err == nil {
		t.Error("fits() accepted a batch route whose row lists nothing")
	}
	batch.batch = nil
	if err := batch.fits(op); err == nil {
		t.Errorf("fits() accepted a row listing %q with no batch route", op.ListFor(console.SurfaceAPI))
	}
}
