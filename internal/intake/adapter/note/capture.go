package note

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/okf"
	"github.com/morris-frank/cappy/internal/platform/provenance"
	publish "github.com/morris-frank/cappy/internal/publish/app"
)

// stampLayout is every instant a markdown prints: absolute, because it is read
// wherever it is pasted, at whatever width and on whatever day.
const stampLayout = "2006-01-02 15:04:05 MST"

// captureVocabulary is publish's CaptureVocabulary, for extract's noteVocabulary
// reason: the vault republishes this note under that territory. publish.Territory
// adds the type, the provenance keys and the seal.
var captureVocabulary = publish.CaptureVocabulary

// CaptureNote is one capture as serve and search hand it over and the vault
// holds it: a publish note, the capture's envelope as frontmatter and its
// words alone inside okf's fence — never a bullet header, never a second
// frontmatter in the body. It is here, beside the vault's writer, and not in
// intake/app because the desk draws it too, for what was captured on its own
// machine, and the desk captures nothing and so does not link intake/app.
//
// A document whose projection is already a note (extract/app's RenderNote,
// sealed) is that note itself, unchanged, so a library document is served as
// extractions/ holds it; a projection in a shape from before notes is its text,
// drawn under this capture's own frontmatter.
func CaptureNote(row domain.CaptureRow, names domain.SlackNames) string {
	if okf.Value(row.Projection, publish.IntegrityKey) != "" {
		return row.Projection
	}
	return publish.Render(captureNote(row, names))
}

func captureNote(row domain.CaptureRow, names domain.SlackNames) publish.Note {
	intake := row.Intake
	association := intake.Association
	var channel, seriesKey string
	if association.SeriesKey != "" && intake.Source.Kind == domain.SourceKindSlack {
		channel = names.Channel(association.SeriesKey)
	} else {
		seriesKey = association.SeriesKey
	}
	var threadHeld string
	if intake.Source.Kind == domain.SourceKindSlack && len(row.Thread) > 0 {
		threadHeld = strconv.Itoa(len(row.Thread))
	}
	var inputs []string
	if hash := intake.Artifact.ContentHash; hash != "" {
		inputs = []string{hash}
	}
	return publish.Note{
		Type:       publish.TypeNote,
		Vocabulary: captureVocabulary,
		Fields: []okf.Field{
			okf.Text("title", subject(intake)),
			// Unquoted, as a meeting note's are, so Dataview reads dates: ISO
			// 8601 starts with no YAML indicator.
			okf.Verbatim("date", day(association.OccurredAt)),
			okf.Verbatim("occurredAt", occurredAt(association)),
			okf.Text("dateSource", string(association.OccurredAtSource)),
			okf.Text("datePrecision", string(association.OccurredAtPrecision)),
			okf.Verbatim("capturedAt", instant(intake.CapturedAt)),
			okf.Text("sourceKind", string(intake.Source.Kind)),
			okf.Text("locator", intake.Source.Locator),
			okf.Text("sourceUrl", strings.TrimSpace(association.SourceURL)),
			okf.List("participants", participants(association.Participants)),
			okf.Text("channel", channel),
			okf.Text("seriesKey", seriesKey),
			okf.Verbatim("threadHeld", threadHeld),
		},
		Body: captureBody(row, names),
		// Derived: the source's words reshaped by a rule, and no model.
		Provenance: provenance.Block{Claim: provenance.Derived, Inputs: inputs},
	}
}

// captureBody is the capture's subject as a heading, then its own message and
// the rest of its thread, each under who said it and when — or, for a
// document, its projection's text, or for bytes nothing put words to, the
// summary a source wrote and where the bytes are.
func captureBody(row domain.CaptureRow, names domain.SlackNames) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n", subject(row.Intake))
	if row.Projection != "" {
		fmt.Fprintf(&b, "\n%s\n", strings.TrimSpace(row.Projection))
		return b.String()
	}
	if len(row.Thread) == 0 {
		for _, paragraph := range wordless(row) {
			fmt.Fprintf(&b, "\n%s\n", paragraph)
		}
		return b.String()
	}

	// The capture's own message first: it is what was picked, and the thread
	// is the context it was said in.
	var others []domain.Message
	for _, message := range row.Thread {
		if message.Key == row.Key {
			markdownMessage(&b, "##", message, names)
		} else {
			others = append(others, message)
		}
	}
	if len(others) > 0 {
		fmt.Fprintf(&b, "\n## The thread, %s\n", held(len(row.Thread)))
		for _, message := range others {
			markdownMessage(&b, "###", message, names)
		}
	}
	return b.String()
}

func day(at time.Time) string {
	if at.IsZero() {
		return ""
	}
	return at.UTC().Format(time.DateOnly)
}

func instant(at time.Time) string {
	if at.IsZero() {
		return ""
	}
	return at.UTC().Format(time.RFC3339)
}

// occurredAt is the instant the source stated, where it stated one finer
// than a day: date already says the day.
func occurredAt(association domain.Association) string {
	if association.OccurredAtPrecision == domain.DatePrecisionDate {
		return ""
	}
	return instant(association.OccurredAt)
}

// held is how many of a thread's messages cappy holds, worded as held: what
// was captured, never the thread's true size.
func held(n int) string {
	if n == 1 {
		return "1 message held"
	}
	return fmt.Sprintf("%d messages held", n)
}

func markdownMessage(b *strings.Builder, level string, message domain.Message, names domain.SlackNames) {
	heading := author(message, names)
	if !message.At.IsZero() {
		heading += ", " + message.At.UTC().Format(stampLayout)
	}
	fmt.Fprintf(b, "\n%s %s\n\n", level, heading)

	text := strings.TrimSpace(message.Text)
	if text == "" {
		text = "_the source sent no text with this one_"
	}
	fmt.Fprintf(b, "%s\n", text)
	if message.Truncated {
		fmt.Fprintf(b, "\n_the source handed over less than the whole text_\n")
	}
}

// wordless is the body's paragraphs for a capture cappy holds no words for:
// the summary a source wrote, if any, then the stated absence naming where the
// bytes are, left out only where a summary stands in for words that read.
func wordless(row domain.CaptureRow) []string {
	held := row.Intake.Artifact.MediaType + " at " + row.Intake.Artifact.Location
	var paragraphs []string
	summary := strings.Join(strings.Fields(row.Intake.Association.Summary), " ")
	if summary != "" {
		paragraphs = append(paragraphs, summary)
	}
	switch {
	case row.Unread != "":
		paragraphs = append(paragraphs, "mario holds "+held+", and its bytes would not read: "+row.Unread)
	case summary == "":
		paragraphs = append(paragraphs, "no source wrote a summary of this one, and mario has no words for it. mario holds "+held+".")
	}
	return paragraphs
}

// author is who sent message: the Slack directory's name beside the id where
// it has one, else what the capture said, else that it said nobody.
func author(message domain.Message, names domain.SlackNames) string {
	if name, ok := names.User(message.Handle); ok {
		return name
	}
	if message.Author == "" {
		return "no source named the sender"
	}
	return message.Author
}

// subject is what a source called this capture, or the locator where it called
// it nothing.
func subject(intake domain.Intake) string {
	if title := strings.Join(strings.Fields(intake.Association.Title), " "); title != "" {
		return title
	}
	return intake.Source.Locator
}

func participants(named []domain.Participant) []string {
	names := make([]string, 0, len(named))
	for _, participant := range named {
		name := participant.DisplayName
		if name == "" {
			name = participant.Handle
		}
		if name != "" {
			names = append(names, name)
		}
	}
	return names
}
