package theme

import (
	"context"
	"image/color"
	"sort"
	"strings"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// Glyphs is cappy's vocabulary for the two things a listing draws that are a
// category rather than a sentence: which source a capture came from, and what
// kind of file it is. A source column is the same six answers on every row, so
// a word there is ten columns spent restating what a mark says at a glance.
//
// Cappy assumes a Nerd Font. Every terminal this is read on is a developer's,
// every one of those is already running a patched font for its prompt, and a
// vocabulary that defended against the machine that is not there would be a
// vocabulary of words. The defence is the opt-out instead — one flag, in
// internal/platform/cli, that both Cobra trees inherit — so a terminal without
// the font is one invocation away from the words it had before, and nothing
// about the reading is guessed.
//
// A Glyphs is a value and never a package-level setting. It reaches a renderer
// through the context the run loop resolved it into, which is what keeps "the
// operator asked for words" a fact a test can construct rather than a global
// somebody has to remember to restore.
//
// The vocabulary is here and not at a call site because these are presentation
// decisions, exactly as a Profile's colours are: a command that constructed its
// own glyph would be a second opinion about what Slack looks like, and the two
// would drift the first time one of them was edited.
type Glyphs struct {
	// nerdFont is false in the zero value, so a Glyphs nobody resolved draws
	// words. The default a *reader* gets is NerdFont, and it is the run loop
	// that says so — a zero value that drew glyphs would mean a test or a
	// caller that forgot to resolve one silently asserted the font.
	nerdFont bool
}

// NerdFont is the vocabulary cappy draws by default: one mark per source and
// per file kind.
func NerdFont() Glyphs { return Glyphs{nerdFont: true} }

// PlainWords is the vocabulary the opt-out selects, and the one every stream
// that is not a person's terminal keeps: the source's own word for itself.
func PlainWords() Glyphs { return Glyphs{} }

// glyphKey is the context key Glyphs travels under. Unexported and of its own
// type, so nothing outside this package can collide with it.
type glyphKey struct{}

// WithGlyphs carries g to whatever renders under ctx.
func WithGlyphs(ctx context.Context, g Glyphs) context.Context {
	return context.WithValue(ctx, glyphKey{}, g)
}

// GlyphsFrom reads the vocabulary ctx carries, defaulting to NerdFont.
//
// The default is here rather than at each caller for the reason every default
// in this package is: a renderer that had to remember to ask for the font is a
// renderer that will one day be written without remembering, and the whole
// point of assuming a Nerd Font is that assuming it costs nobody a line.
func GlyphsFrom(ctx context.Context) Glyphs {
	if g, ok := ctx.Value(glyphKey{}).(Glyphs); ok {
		return g
	}
	return NerdFont()
}

// sourceGlyphs is one mark per source kind cappy can capture from, keyed by
// the kind's own string — internal/platform may not import a bounded context,
// and the string is the seam the rest of the estate already crosses on.
//
// Three of them are the vendor's own logo, out of the Material Design block
// Nerd Fonts has carried since v2: a brand is something a reader recognises
// before they read, and Slack drawn as a hash or HubSpot as a briefcase spends
// a column saying what a source *is* to somebody who already knows which
// vendor it is. The tofu argument that used to keep this vocabulary inside the
// Font Awesome 4 block is not abandoned, it is narrowed to the thing it is
// actually about: what must never be drawn as a box is a source nobody has
// chosen a mark for, and Source already answers that with the source's own
// word rather than with a mark somebody guessed at. A block is not off-limits
// — a mark is picked for a source that has a logo, and a font too old to hold
// it is one --no-glyphs away from the words it had before.
var sourceGlyphs = map[string]string{
	"teams":      "\U000f02bb", // nf-md-microsoft_teams
	"onedrive":   "\uf0c2",     // fa-cloud: the drive the recording was read from
	"slack":      "\U000f04b1", // nf-md-slack
	"hubspot":    "\U000f0d17", // nf-md-hubspot
	"local-file": "\uf15b",     // fa-file: whatever somebody handed cappy
	"link":       "\uf0c1",     // fa-link: a public URL somebody handed cappy
	"zotero":     "\uf10d",     // fa-quote-left: Nerd Fonts carries no Zotero logo
	"literature": "\uf19d",     // fa-graduation-cap: papers a saved query found
	"sessions":   "\uf086",     // fa-comments: this machine's agent sessions
}

// sourceInks is the colour each source is named in, wherever it is named: the
// mark under the font, the source's own word without it, the same value
// either way. A mark identifies a vendor and a colour is half of how a vendor
// is recognised, so a Slack logo in the terminal's foreground is a logo with
// its brand taken off.
//
// These are absolute values for the mark's reason and not an ink chosen at
// three depths: a logo is one value, and a downsample of it is still that logo.
// Each is the vendor's own hue, lifted where the vendor's own value is too
// dark to read on a dark ground — Slack's aubergine is #4A154B, which on the
// terminal every one of these is read in is very nearly the background.
//
// Two sources are not brands. A file or a link somebody handed cappy have no vendor to be recognised as, and inventing a colour
// for them would say a brand is there; they take one unbranded grey.
var sourceInks = map[string]color.Color{
	"teams":      lipgloss.Color("#6264A7"),
	"onedrive":   lipgloss.Color("#2B88D8"),
	"slack":      lipgloss.Color("#9A5AA3"),
	"hubspot":    lipgloss.Color("#FF7A59"),
	"local-file": unbranded,
	"link":       unbranded,
	"sessions":   unbranded,
	// PubMed and bioRxiv are where a paper was found, not whose it is.
	"literature": unbranded,
	"zotero":     lipgloss.Color("#CC2936"),
}

// unbranded is the grey a source with no brand is named in.
var unbranded = lipgloss.Color("#8A857C")

// Brand is the style a source is named in.
//
// A source nobody has chosen an ink for is drawn unstyled, which is Source's
// rule about marks read for colour: a seventh source wearing a sixth's brand
// is two vendors that look like one, and the fallback that says nothing is the
// only honest one. Adding a source, its mark and its ink is then one review.
//
// It is a package-level function rather than a Profile field because it is
// keyed by a source rather than named for a meaning: Profile holds a fixed set
// of styles a command picks from, and this is one fact per row of a vocabulary
// that already lives here, beside the mark it colours.
func Brand(kind string) lipgloss.Style {
	if ink, ok := sourceInks[kind]; ok {
		return lipgloss.NewStyle().Foreground(ink)
	}
	return lipgloss.NewStyle()
}

// fileGlyphs is one mark per artifact kind the capture paths produce. "file"
// is the localfile fallback for bytes no signature matched, and it shares
// fa-file with the local-file source deliberately: both mean "bytes, and
// nothing more is known".
var fileGlyphs = map[string]string{
	"note":         "",      // fa-sticky-note-o: what cappy published into the vault
	"recording":    "",      // fa-film
	"transcript":   "",      // fa-file-text-o
	"message":      "",      // fa-comment
	"huddle_notes": "",      // fa-file-text
	"export":       "",      // fa-archive
	"audio":        "",      // fa-music
	"video":        "",      // fa-film
	"file":         "",      // fa-file
	"page":         "\uf0ac", // fa-globe: a fetched HTML page
	"document":     "\uf1c1", // fa-file-pdf-o: a fetched PDF or office document
	// An agent session held redacted, by the harness that wrote it.
	// Each is its vendor's logo from the Codicons set, which Nerd Fonts carries
	// from v3.5; an older font is one --no-glyphs away from the words.
	"claude-code": "\uec82", // nf-cod-claude
	"codex":       "\uec81", // nf-cod-openai
	// Not a kind but where one is: a file held in hosted custody, which this
	// machine cannot open. "h" in a files column, "hosted" in a label.
	"hosted": "\uf1c0", // fa-database
}

// originGlyphs is one mark per place a saved task can be written down, keyed
// by agentrun's TaskOrigin string for sourceGlyphs' reason. "unknown" is the
// empty origin — a task saved before origins were recorded — and has a mark
// of its own so a task nobody recorded never borrows a recorded one's.
var originGlyphs = map[string]string{
	"terminal":   "\uf120", // fa-terminal: cappy-worker backlog add or route
	"microphone": "\uf130", // fa-microphone: the desk's task pad
	"board":      "\uf0db", // fa-columns: the tasks tab's n form
	"telegram":   "\uf2c6", // fa-telegram: /add, /route or the composer's save
	"chat-reply": "\uf112", // fa-reply: a reply no session answers
	"api":        "\uf1e6", // fa-plug: the worker's API
	"unknown":    "\uf128", // fa-question
}

// Origin draws where a saved task was written down, under Source's rule; the
// empty origin is drawn as "unknown" and never guessed. Only the kind before
// a ':' is drawn — "api:x@y" is api's mark — and the member after it is the
// caller's to draw.
func (g Glyphs) Origin(origin string) string {
	origin, _, _ = strings.Cut(origin, ":")
	if origin == "" {
		origin = "unknown"
	}
	return g.draw(originGlyphs, origin)
}

// OriginWidth is the column every Origin fits in, in cells.
//
// Measured over the vocabulary rather than stated, so the column is right by
// construction on the day an origin is added — a constant here would be a
// second place the list of origins lives, and the one nobody edits.
//
// It is the *whole* vocabulary and not the origins a given listing holds: a
// column that resized as the library gained its first Slack task would reflow
// the list under a reader who had not asked for anything.
func (g Glyphs) OriginWidth() int { return g.width(originGlyphs) }

// Source draws kind as a mark, or returns the kind's own word.
//
// A kind with no mark is drawn as its word even under the glyph vocabulary,
// and that is the rule rather than a gap: a seventh source is a word nobody
// has chosen a glyph for yet, and drawing it as the unknown mark would make
// two different sources look like one thing on the list. Adding a source and
// adding its glyph are then the same review.
func (g Glyphs) Source(kind string) string {
	return g.draw(sourceGlyphs, kind)
}

// FileKind draws an artifact kind as a mark, under Source's rule.
func (g Glyphs) FileKind(kind string) string {
	return g.draw(fileGlyphs, kind)
}

func (g Glyphs) draw(vocabulary map[string]string, key string) string {
	if !g.nerdFont {
		return key
	}
	if glyph, ok := vocabulary[key]; ok {
		return glyph
	}
	return key
}

// statusGlyphs is one mark per word a workspace board row's status badge can
// say, keyed by the word itself. The board decides which word a row earns —
// that is its reading of the row's signals — and this is only how each word
// is drawn, for Source's reason: a second opinion about what "merged" looks
// like would drift the first time one of the two was edited. Every mark sits
// in the Font Awesome 4 block, and "unknown" has one of its own so a row
// nothing measured never borrows the mark of a row something did.
var statusGlyphs = map[string]string{
	"running":  "\uf04b", // fa-play: a session measured running
	"writing":  "\uf040", // fa-pencil: a transcript written moments ago, unmeasured
	"dead":     "\uf04d", // fa-stop
	"failing":  "\uf057", // fa-times-circle
	"changes":  "\uf06a", // fa-exclamation-circle
	"gone":     "\uf127", // fa-chain-broken: the upstream went
	"dirty":    "\uf069", // fa-asterisk
	"unpushed": "\uf0ee", // fa-cloud-upload
	"ready":    "\uf058", // fa-check-circle
	"behind":   "\uf0ed", // fa-cloud-download
	"review":   "\uf06e", // fa-eye: a review asked of the operator
	"waiting":  "\uf252", // fa-hourglass-half: a review asked of somebody else
	"checks":   "\uf110", // fa-spinner
	"draft":    "\uf016", // fa-file-o
	"merged":   "\uf126", // fa-code-fork
	"stale":    "\uf017", // fa-clock-o
	"pushed":   "\uf093", // fa-upload: pushed, and no pull request yet
	"open":     "\uf10c", // fa-circle-o
	"quiet":    "\uf068", // fa-minus
	"unknown":  "\uf128", // fa-question
	"error":    "\uf071", // fa-exclamation-triangle: a repository that would not read
	// A run's outcome, in runlog/app's RunWords; "unknown" is the shared mark.
	"ok":     "\uf00c", // fa-check
	"failed": "\uf00d", // fa-times
}

// bandGlyphs is one mark per band a workspace board ranks its rows into, keyed
// by the band's own word. It draws the repos tab's legend, where a mark and a
// count say what the row badges below say at length; a band whose meaning is
// one status's borrows that status's mark, so the legend and the rows agree.
var bandGlyphs = map[string]string{
	"live":    "\uf04b", // fa-play: running's mark
	"blocked": "\uf05e", // fa-ban
	"act":     "\uf0a4", // fa-hand-o-right
	"wait":    "\uf252", // fa-hourglass-half: waiting's mark
	"tidy":    "\uf014", // fa-trash-o
	"quiet":   "\uf068", // fa-minus: quiet's mark
	// The loop's pacing and the tasks to do, which cappy launch's header
	// draws beside live.
	"hold":  "\uf04c", // fa-pause: a hold somebody wrote
	"floor": "\uf0e4", // fa-tachometer: the quota floor holding the loop
	"boost": "\uf135", // fa-rocket
	"clock": "\uf017", // fa-clock-o: the loop running on its clock
	"to do": "\uf0ae", // fa-tasks
}

// Band draws a board band as its mark, or returns the band's own word.
func (g Glyphs) Band(word string) string { return g.draw(bandGlyphs, word) }

// Status draws a board row's status badge: the word's mark and the word under
// the font, the word alone without it. The word stays under the font because
// a badge is read by people who have not learned two dozen marks, and a mark
// is what finds the row before the word is read.
func (g Glyphs) Status(word string) string {
	if glyph, ok := statusGlyphs[word]; ok && g.nerdFont {
		return glyph + " " + word
	}
	return word
}

// StatusMark draws a status word as its mark alone, or returns the word: for a
// list that names each item beside the mark rather than in a badge column.
func (g Glyphs) StatusMark(word string) string { return g.draw(statusGlyphs, word) }

// StatusWidth is the column every Status fits in, in cells, measured over the
// whole vocabulary for OriginWidth's reason.
func (g Glyphs) StatusWidth() int {
	widest := 0
	for word := range statusGlyphs {
		widest = max(widest, ansi.StringWidth(g.Status(word)))
	}
	return widest
}

func (g Glyphs) width(vocabulary map[string]string) int {
	keys := make([]string, 0, len(vocabulary))
	for key := range vocabulary {
		keys = append(keys, key)
	}
	// Sorted so the walk is deterministic, which matters only for a failure
	// that reads the same twice.
	sort.Strings(keys)

	widest := 0
	for _, key := range keys {
		widest = max(widest, ansi.StringWidth(g.draw(vocabulary, key)))
	}
	return widest
}

// badgeGlyphs is one mark per target a workspace board's detail pane can
// offer a badge for, keyed by the kind of target rather than by its label,
// because a pull request's label is its number.
var badgeGlyphs = map[string]string{
	"pull-request": "", // fa-github: the page o opens
	"session":      "", // fa-terminal: a line that returns to the session
	"worktree":     "", // fa-folder-open
}

// Badge draws a target the detail pane links to: the kind's mark and the
// label under the font, the label alone without it, for Status's reason.
func (g Glyphs) Badge(kind, label string) string {
	if glyph, ok := badgeGlyphs[kind]; ok && g.nerdFont {
		return glyph + " " + label
	}
	return label
}

// SourceLabel names a source for a reader who has not learned the marks: the
// mark and the word under the font, the word alone without it, for Status's
// reason. A source with no mark is its word under both.
func (g Glyphs) SourceLabel(kind string) string { return g.label(sourceGlyphs, kind) }

// FileKindLabel names an artifact kind under SourceLabel's rule.
func (g Glyphs) FileKindLabel(kind string) string { return g.label(fileGlyphs, kind) }

func (g Glyphs) label(vocabulary map[string]string, key string) string {
	if glyph, ok := vocabulary[key]; ok && g.nerdFont {
		return glyph + " " + key
	}
	return key
}
