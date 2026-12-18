// Package provenance is the block a derived artifact carries to say how it
// came to be: which kind of claim it is, what produced it, from which bytes,
// and — where a model wrote it — which model under which prompt.
//
// One type, beside contenthash and idgen, because the same few facts were
// about to be spelled once per artifact: a meeting document, a reader's
// summary, a cleaned projection and two kinds of note each need them, and two
// spellings of "inferred" are two claims a reader has to learn to reconcile.
// It is carried by the meeting document and note, a reader's summary, a
// cleaned projection (naming its converter), a corrected dictation (a
// declined one marked so), a
// transcript note, a session note (publish/app's RenderSession), a predicted
// session title (intake/app's SessionRow), the task digest (agentrun/app's
// DigestRecord), an inferred session tag (llm/app's SessionTagger), and a
// proposed issue a recorder extracted (meeting/app's ProposeIssues).
//
// A field nobody knew is left empty and omitted, never filled with a guess:
// a block saying only "derived, from these bytes" is a smaller true statement,
// not a broken one.
package provenance

import (
	"path"
	"runtime/debug"
	"sync"

	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/okf"
)

// Claim is what kind of statement an artifact makes. Measured is what a
// source said or a sensor recorded; derived is computed from inputs by a rule
// or a model asked only to reshape them; inferred is a model's reading that
// says something its inputs do not say in so many words.
type Claim string

const (
	Measured Claim = "measured"
	Derived  Claim = "derived"
	Inferred Claim = "inferred"
)

// Block is one artifact's provenance. Inputs are content hashes; Declined is
// why the model pass that would have produced this did not, so an artifact
// that is its input again says so instead of passing for the pass's output.
type Block struct {
	Claim         Claim    `json:"claim"`
	Tool          string   `json:"tool,omitempty"`
	Version       string   `json:"version,omitempty"`
	RunID         string   `json:"runId,omitempty"`
	Model         string   `json:"model,omitempty"`
	PromptVersion string   `json:"promptVersion,omitempty"`
	Inputs        []string `json:"inputs,omitempty"`
	Declined      string   `json:"declined,omitempty"`
	// Converter names what turned a document's bytes into the text this
	// artifact is made from — "docling", "openrouter/mistral-ocr" — where one
	// did: two OCR engines read one page differently, so a reader comparing
	// projections needs to know which read it. A transcript's names what
	// re-encoded its audio before the speech model heard it, where something
	// did, for the same reason.
	Converter string `json:"converter,omitempty"`
}

// Stamped is b with the running binary's name and version, which only the
// process knows. Not every artifact may carry them: one whose bytes are its
// address would move with every release (see the meeting schema).
func (b Block) Stamped() Block {
	b.Tool, b.Version = binary()
	return b
}

// Prompt is a prompt's version: the hash of its instruction, so a reworded
// prompt is a new version without anybody remembering to bump one.
func Prompt(instruction string) string { return contenthash.String(instruction) }

// Keys are the frontmatter keys Fields writes, prefixed mario as the other note
// keys are so none of them is mistaken for the operator's.
var Keys = []string{"marioClaim", "marioTool", "marioVersion", "marioRun", "marioModel", "marioPrompt", "marioInputs", "marioDeclined", "marioConverter"}

// Fields is b as frontmatter, in Keys' order; okf skips an empty one.
func (b Block) Fields() []okf.Field {
	return []okf.Field{
		okf.Verbatim(Keys[0], string(b.Claim)),
		okf.Text(Keys[1], b.Tool),
		okf.Text(Keys[2], b.Version),
		okf.Text(Keys[3], b.RunID),
		okf.Text(Keys[4], b.Model),
		okf.Text(Keys[5], b.PromptVersion),
		okf.List(Keys[6], b.Inputs),
		okf.Text(Keys[7], b.Declined),
		okf.Text(Keys[8], b.Converter),
	}
}

// binary reads the build once: it cannot change while the process runs.
var binary = sync.OnceValues(func() (string, string) { return build(debug.ReadBuildInfo()) })

// build names the binary by its main package and versions it by its module
// version, which the go command stamps from the release tag; a checkout build
// has none and is named by its commit instead. cappy-worker's -X main.version is
// the same tag, so it is not read separately — and cannot be, from here.
func build(info *debug.BuildInfo, ok bool) (tool, version string) {
	if !ok || info == nil {
		return "", "dev"
	}
	tool = path.Base(info.Path)
	if v := info.Main.Version; v != "" && v != "(devel)" {
		return tool, v
	}
	var revision, modified string
	for _, setting := range info.Settings {
		switch setting.Key {
		case "vcs.revision":
			revision = setting.Value
		case "vcs.modified":
			modified = setting.Value
		}
	}
	switch {
	case revision == "":
		return tool, "dev"
	case modified == "true":
		return tool, revision + "+dirty"
	}
	return tool, revision
}
