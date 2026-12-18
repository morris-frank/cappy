// Package console holds the operation catalogue: the one list of what cappy
// answers to, and which surface offers each operation under which verb.
//
// It exists because the same capability was described three times — once as a
// Cobra command tree, once as the menu a chat client advertised, and once
// as the switch that actually routed a chat message. Three lists drift in one
// direction only: a surface advertises something it can no longer route, the
// human taps it, and nothing comes back. `/wt` reached production exactly that
// way.
//
// A surface reads the catalogue; the catalogue knows nothing about any surface
// beyond its name. That is what lets two surfaces meet here rather than at each
// other, which is the invariant .golangci.yml's surface-crosstalk rules
// enforce from the other side.
package console

import (
	"fmt"
	"slices"
	"strings"
)

// Surface is one place an operation can be offered from. A surface is named
// here and implemented elsewhere: the catalogue records that the API offers
// `backlog-add`, and internal/surface/api is what makes that true.
type Surface string

const (
	// SurfaceWorker is the everyday binary — cmd/cappy-worker, the Cobra command
	// tree an operator has on their PATH all day. It was `cli` until the estate
	// became parallel binaries, at which point "the CLI" had stopped naming one
	// thing: more than one of the surfaces below is a Cobra tree.
	SurfaceWorker Surface = "cappy-worker"
	// SurfaceCappy is the desk client — cmd/cappy, the Cobra tree a dev
	// installs. It holds no credential, so every operation it offers is
	// answered by a worker's API; a surface of its own for SurfaceCorpus's
	// reason, since it is one more binary on somebody's PATH.
	SurfaceCappy Surface = "cappy"
	// SurfaceSlack is the Slack app — internal/surface/slack, connected by
	// `cappy-worker watch` over Socket Mode. A verb here is never typed: a mention
	// of @mario, or a direct message, is the one operation it answers, so its
	// verb names the row and the mention's words are its text.
	SurfaceSlack Surface = "slack"
	// SurfaceCorpus is the capture binary — cmd/cappy-corpus, capture and
	// publication. A surface rather than a flavour of SurfaceWorker because a
	// surface is "one place an operation can be offered from", and two binaries
	// are two places: an operator who has `cappy-worker` on their PATH and not
	// `cappy-corpus` can reach exactly the operations bound there and none of the
	// ones bound here. Modelling both as one surface would make Conformance
	// unsatisfiable — each binary would be reported as claiming every verb the
	// other one routes, permanently, and the only way to keep the check green
	// would be to stop running it.
	//
	// That argument is the whole reason there is no `cli` surface any more. It
	// was first written about cmd/noteblock, which no longer exists; a surface
	// is retired by moving its rows, and this one has outlived two of them.
	SurfaceCorpus Surface = "cappy-corpus"
	// SurfaceREST is the corpus over HTTP — internal/surface/corpus,
	// served by `cappy-corpus serve`. The verb is the last path segment, and
	// the argument a query parameter named by the row's Argument: `search` is `GET /v1/search?query=<query>`.
	SurfaceREST Surface = "rest"
	// SurfaceAPI is the worker's API — internal/surface/api, served by
	// `cappy-worker watch` on a listener of its own, and the first that writes.
	// A desk client reaches the worker through it and nothing else, so every
	// act that client's board offers is a row bound here. Its verb is the
	// operation's own name, the route `/v1/<name>`: GET for a read, POST for a
	// mutating row, the arguments a JSON body named by the row's Argument.
	// Who may call it is the listener's: IAP's verified caller hosted, the
	// configured operator on a workstation's loopback.
	SurfaceAPI Surface = "api"
)

// Surfaces is every surface the catalogue may bind an operation to, in the
// order a human would read them. A seventh surface is one entry here plus its
// bindings; nothing else in this package enumerates them.
//
// Each composition root is a surface in this sense, which is why cappy-worker,
// cappy and cappy-corpus are here. None of the others is a root: internal/surface/api
// is started by `cappy-worker watch`, and
// internal/surface/corpus, which serves rest, by `cappy-corpus serve`.
func Surfaces() []Surface {
	return []Surface{SurfaceWorker, SurfaceCappy, SurfaceCorpus, SurfaceSlack, SurfaceAPI, SurfaceREST}
}

// nests says whether a surface can offer a command below another, which is
// what a Binding's multi-word Verb is: the three Cobra trees can, and a chat
// command or a route segment cannot.
func nests(surface Surface) bool {
	return surface == SurfaceWorker || surface == SurfaceCappy || surface == SurfaceCorpus
}

// Arity is how much an operation takes from the invocation.
type Arity int

const (
	// ArityNone takes nothing: `cappy-worker account runs`, `/list`.
	ArityNone Arity = iota
	// ArityOne takes exactly one token, an identifier or a path:
	// `cappy-corpus ingest <path>`, `cappy-worker backlog add <path>`.
	ArityOne
	// ArityOptionalOne takes that one token or nothing:
	// `cappy speech say [path]`. It is not a convenience — an
	// operation earns it by having an answer of its own when the token is
	// absent, and the absent case must be the one a bare invocation should
	// get. A command whose missing argument is an operator's mistake stays
	// ArityOne, because exit 2 is what tells them so.
	ArityOptionalOne
	// ArityText takes the rest of the line as free prose: `/add <task>`.
	// No CLI operation takes it today, which is a fact about the CLI's
	// arity helpers rather than a rule — a command that took a sentence
	// would need one.
	ArityText
	// ArityTwo takes exactly two tokens, named by the two words of Argument:
	// `cappy-worker backlog finish <task> <pull-request-url>`. A terminal, or the
	// api's JSON body with one field per word; chat spells no such
	// thing.
	ArityTwo
)

// Operation is one thing cappy does. Its Name is what the operation *is*; the
// verb a human types is per surface, because the estate had two operations
// that both wanted to be typed `status` — the repository board and the priced
// endpoint board, since deleted. Pretending they were one operation would have
// been a rename of somebody's working chat command; pretending they are the same
// name would have made "unique" meaningless.
type Operation struct {
	// Name identifies the operation across the whole catalogue.
	Name string
	// Summary is the one line a menu or a --help shows, so it stays a line.
	Summary string
	// Capability names what answers the operation: the bounded context, as
	// it appears under internal/. It is what makes "which surfaces can
	// offer this" answerable without reading the handler — a capability
	// that is not wired into a surface's composition root cannot be
	// offered there.
	Capability string
	// Arity is how much of the invocation the operation consumes.
	Arity Arity
	// Argument names the single value ArityOne and ArityText take, without
	// brackets: "path", "id", "task". Empty for ArityNone. Surfaces render
	// it — `cappy-corpus ingest <path>`, `/add <task>` — from this one string,
	// so the CLI's use line and the chat menu cannot disagree about it.
	Argument string
	// Mutating says the operation changes something outside cappy's own
	// output: it writes bytes, launches a process, or moves a queue entry.
	// A surface that asks before acting asks on this.
	Mutating bool
	// Bindings are the surfaces that offer this operation, and the verb
	// each one uses.
	Bindings []Binding
}

// Binding is one surface's offer of an operation.
type Binding struct {
	Surface Surface
	// Verb is what the human types on that surface: the Cobra command's path
	// below the root, or the slash command without its slash. It is usually
	// the operation's own name and is allowed to differ — see Operation's doc
	// for the one case in the estate that does.
	//
	// On a Cobra surface it may be several words — `backlog add`, `pull teams` —
	// because a verb held as one word had to be unique across the whole tree
	// rather than per level, and the verb map that nests `add` under two
	// groups made that uniqueness false. A chat command and a route segment
	// cannot nest, so those surfaces stay one word, which New checks.
	//
	// The path is the words typed after the binary, single-spaced, and each
	// main's conformance walk keys every runnable command by its own
	// CommandPath. A group such as `backlog`, `changes` or `push` is not an
	// operation: it runs nothing and has no row.
	//
	// Every binary's paths are area-first, `<area> <action>` — cappy-worker's
	// `recording clean`, `loop step` — and bare at each root are only the
	// lifecycle verbs, full screens, servers and git's protocol. Verb-first
	// (`delete branch`, `list runs`) was rejected: it scatters one area across
	// every verb's parent and groups --help by action.
	Verb string
	// Shape, when set, is what this surface takes instead of what the
	// operation's own Arity and Argument describe. Nil — the usual case —
	// means the two agree.
	//
	// It exists because a capability reachable from two surfaces is reachable
	// in the shape each can express, and `speak` is the first row where those
	// shapes genuinely differ: a terminal hands it a file path, and a chat
	// message carries the text itself. Without this, one of the two surfaces
	// would advertise the other's argument — `/speak <path>`, naming a
	// filesystem the person holding the phone cannot see.
	Shape *Shape
}

// Shape is one binding's argument contract: how much of the invocation it
// takes, and what that value is called. The same two fields Operation carries,
// because it is the same question asked per surface.
type Shape struct {
	Arity    Arity
	Argument string
	// List and Flags are the API's alone, a JSON body being the one invocation
	// that can spell them: List a field carrying many Arguments in its stead,
	// Flags the optional booleans beside either, in the order a write hears them.
	List  string
	Flags []string
}

// Catalogue is a validated set of operations. It is a value: two callers
// holding one catalogue cannot make it disagree with itself.
type Catalogue struct {
	operations []Operation
}

// New validates a set of operations and returns the catalogue holding them.
//
// The invariants are the ones a surface depends on to route without guessing:
// a name means one operation, a verb on one surface means one operation, an
// operation that takes an argument names it, and every operation is offered
// somewhere. A catalogue that cannot be built is a programming error rather
// than an operator's mistake, which is why Default panics on it and this
// returns the error for the test that proves Default cannot.
func New(operations []Operation) (Catalogue, error) {
	seen := map[string]bool{}
	verbs := map[Surface]map[string]string{}

	for _, op := range operations {
		switch {
		case op.Name == "":
			return Catalogue{}, fmt.Errorf("console: an operation has no name")
		case op.Name != strings.ToLower(op.Name):
			return Catalogue{}, fmt.Errorf("console: operation %q is not lowercase", op.Name)
		case seen[op.Name]:
			return Catalogue{}, fmt.Errorf("console: operation %q is declared twice", op.Name)
		case op.Summary == "":
			return Catalogue{}, fmt.Errorf("console: operation %q has no summary", op.Name)
		case op.Capability == "":
			return Catalogue{}, fmt.Errorf("console: operation %q names no capability", op.Name)
		case op.Arity == ArityNone && op.Argument != "":
			return Catalogue{}, fmt.Errorf("console: operation %q takes no argument but names one (%q)", op.Name, op.Argument)
		case op.Arity != ArityNone && op.Argument == "":
			return Catalogue{}, fmt.Errorf("console: operation %q takes an argument and does not name it", op.Name)
		case (op.Arity == ArityTwo) != (len(strings.Fields(op.Argument)) == 2):
			return Catalogue{}, fmt.Errorf("console: operation %q must name two arguments exactly when it takes two (%q)", op.Name, op.Argument)
		case len(op.Bindings) == 0:
			return Catalogue{}, fmt.Errorf("console: operation %q is offered by no surface, so nothing can reach it", op.Name)
		}
		seen[op.Name] = true

		for _, binding := range op.Bindings {
			if !slices.Contains(Surfaces(), binding.Surface) {
				return Catalogue{}, fmt.Errorf("console: operation %q is bound to unknown surface %q", op.Name, binding.Surface)
			}
			if binding.Verb == "" {
				return Catalogue{}, fmt.Errorf("console: operation %q has an empty verb on %s", op.Name, binding.Surface)
			}
			if binding.Verb != strings.ToLower(binding.Verb) {
				return Catalogue{}, fmt.Errorf("console: operation %q's %s verb %q is not lowercase", op.Name, binding.Surface, binding.Verb)
			}
			if words := strings.Fields(binding.Verb); strings.Join(words, " ") != binding.Verb {
				return Catalogue{}, fmt.Errorf("console: operation %q's %s verb %q is not words separated by single spaces", op.Name, binding.Surface, binding.Verb)
			} else if len(words) > 1 && !nests(binding.Surface) {
				return Catalogue{}, fmt.Errorf("console: operation %q's %s verb %q is a path, and %s cannot nest a command", op.Name, binding.Surface, binding.Verb, binding.Surface)
			}
			if shape := binding.Shape; shape != nil {
				if shape.Arity == ArityNone && shape.Argument != "" {
					return Catalogue{}, fmt.Errorf("console: operation %q takes no argument on %s but names one (%q)", op.Name, binding.Surface, shape.Argument)
				}
				if shape.Arity != ArityNone && shape.Argument == "" {
					return Catalogue{}, fmt.Errorf("console: operation %q takes an argument on %s and does not name it", op.Name, binding.Surface)
				}
				if err := shape.body(op.Name, binding.Surface); err != nil {
					return Catalogue{}, err
				}
			}
			if verbs[binding.Surface] == nil {
				verbs[binding.Surface] = map[string]string{}
			}
			if owner, taken := verbs[binding.Surface][binding.Verb]; taken {
				return Catalogue{}, fmt.Errorf("console: %s verb %q is claimed by both %q and %q", binding.Surface, binding.Verb, owner, op.Name)
			}
			verbs[binding.Surface][binding.Verb] = op.Name
		}
	}

	return Catalogue{operations: slices.Clone(operations)}, nil
}

// Operations returns every operation, in catalogue order.
func (c Catalogue) Operations() []Operation { return slices.Clone(c.operations) }

// For returns the operations one surface offers, in catalogue order. A surface
// renders its own menu from this, so the advertised set is the catalogue's set
// by construction.
func (c Catalogue) For(surface Surface) []Operation {
	var out []Operation
	for _, op := range c.operations {
		if _, ok := op.Binding(surface); ok {
			out = append(out, op)
		}
	}
	return out
}

// Resolve maps a verb typed on one surface to the operation it names. The
// second return says whether the catalogue knows it at all, which is what lets
// a surface answer "unknown command" instead of going quiet.
func (c Catalogue) Resolve(surface Surface, verb string) (Operation, bool) {
	for _, op := range c.operations {
		if binding, ok := op.Binding(surface); ok && binding.Verb == verb {
			return op, true
		}
	}
	return Operation{}, false
}

// Lookup finds an operation by name, whatever surface offers it.
func (c Catalogue) Lookup(name string) (Operation, bool) {
	for _, op := range c.operations {
		if op.Name == name {
			return op, true
		}
	}
	return Operation{}, false
}

// Conformance compares what the catalogue says a surface offers with what that
// surface can actually route, given as the operation names it holds a handler
// for. It reports both directions, because both are defects:
//
//   - an operation the surface claims and cannot route is a command a human is
//     offered, taps, and gets nothing back from;
//   - a handler the catalogue does not name is a capability that exists and is
//     invisible — nothing advertises it, and the next reader of the catalogue
//     will believe it is not there.
//
// The check lives here rather than in a test of its own because nothing may
// import a surface: a surface under internal/surface has no inbound edges, so
// the walk cannot be written once in one place that sees them all. Each surface
// calls this with its own routing table instead, which is the same check run
// from the only side that can see the answer.
func (c Catalogue) Conformance(surface Surface, routed []string) error {
	handled := map[string]bool{}
	for _, name := range routed {
		handled[name] = true
	}

	var unrouted []string
	for _, op := range c.For(surface) {
		if !handled[op.Name] {
			unrouted = append(unrouted, op.Name)
		}
		delete(handled, op.Name)
	}

	var uncatalogued []string
	for name := range handled {
		uncatalogued = append(uncatalogued, name)
	}
	slices.Sort(uncatalogued)

	switch {
	case len(unrouted) > 0 && len(uncatalogued) > 0:
		return fmt.Errorf("console: %s claims %v without routing them, and routes %v without cataloguing them",
			surface, unrouted, uncatalogued)
	case len(unrouted) > 0:
		return fmt.Errorf("console: %s claims %v without routing them, so they look broken rather than absent",
			surface, unrouted)
	case len(uncatalogued) > 0:
		return fmt.Errorf("console: %s routes %v, which the catalogue does not name, so nothing advertises them",
			surface, uncatalogued)
	}
	return nil
}

// Binding returns this operation's binding on one surface.
func (o Operation) Binding(surface Surface) (Binding, bool) {
	for _, binding := range o.Bindings {
		if binding.Surface == surface {
			return binding, true
		}
	}
	return Binding{}, false
}

// Verb is what a human types for this operation on one surface, or "" where the
// surface does not offer it.
func (o Operation) Verb(surface Surface) string {
	if binding, ok := o.Binding(surface); ok {
		return binding.Verb
	}
	return ""
}

// Leaf is the last word of the verb on one surface — the Cobra command's own
// name, which is all its Use line can hold — or "" where the surface does not
// offer the operation.
func (o Operation) Leaf(surface Surface) string {
	words := strings.Fields(o.Verb(surface))
	if len(words) == 0 {
		return ""
	}
	return words[len(words)-1]
}

// shape is what one surface's binding takes: the binding's own override where
// it has one, and the operation's own contract otherwise. A surface the
// operation is not bound to gets the operation's, which is what makes the two
// accessors below safe to call from a renderer walking every row.
func (o Operation) shape(surface Surface) Shape {
	if binding, ok := o.Binding(surface); ok && binding.Shape != nil {
		return *binding.Shape
	}
	return Shape{Arity: o.Arity, Argument: o.Argument}
}

// body checks a shape's List and Flags: the API's, one word each, and none
// an argument's name nor another's.
func (s Shape) body(operation string, surface Surface) error {
	if s.List == "" && len(s.Flags) == 0 {
		return nil
	}
	taken := strings.Fields(s.Argument)
	switch {
	case surface != SurfaceAPI:
		return fmt.Errorf("console: operation %q names a body field on %s, and only %s has a body", operation, surface, SurfaceAPI)
	case s.List != "" && s.Arity == ArityNone:
		return fmt.Errorf("console: operation %q lists %q on %s and takes no argument to list", operation, s.List, surface)
	}
	for _, field := range append([]string{s.List}, s.Flags...) {
		if field == "" {
			continue
		}
		if len(strings.Fields(field)) != 1 || field != strings.ToLower(field) || slices.Contains(taken, field) {
			return fmt.Errorf("console: operation %q's body field %q on %s is not one lowercase word of its own", operation, field, surface)
		}
		taken = append(taken, field)
	}
	return nil
}

// ListFor names the body field carrying many of this operation's arguments on
// one surface, or "" where it takes one.
func (o Operation) ListFor(surface Surface) string { return o.shape(surface).List }

// FlagsFor names the optional booleans this operation's body may carry on one
// surface, in the order a write hears them, or none.
func (o Operation) FlagsFor(surface Surface) []string { return o.shape(surface).Flags }

// ArityFor is how much of the invocation this operation consumes on one
// surface.
func (o Operation) ArityFor(surface Surface) Arity { return o.shape(surface).Arity }

// ArgumentFor names the value this operation takes on one surface, without
// brackets — what an arity refusal calls it.
func (o Operation) ArgumentFor(surface Surface) string { return o.shape(surface).Argument }

// PlaceholderFor renders the argument as that surface's menu or usage line
// shows it: "<path>", "[name]" where it is optional, or "" where it takes none.
// The brackets are the convention a terminal already reads, and they are the
// only place an optional argument is visible before it is left out.
func (o Operation) PlaceholderFor(surface Surface) string {
	shape := o.shape(surface)
	if shape.Argument == "" {
		return ""
	}
	if shape.Arity == ArityOptionalOne {
		return "[" + shape.Argument + "]"
	}
	return "<" + strings.Join(strings.Fields(shape.Argument), "> <") + ">"
}
