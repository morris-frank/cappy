package app

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/yuin/goldmark-emoji/definition"

	"github.com/morris-frank/cappy/internal/platform/okf"
	"github.com/morris-frank/cappy/internal/platform/web"
)

// A Slack id is never drawn: the note keeps it, since the capture is the
// record, and the page draws the name Slack's directory gave it beside it,
// else that nobody named it.
const (
	unnamedChannel = "Unnamed channel"
	unknownMember  = "Unknown member"
)

var (
	slackID      = regexp.MustCompile(`^[CDGUW][A-Z0-9]*[0-9][A-Z0-9]*$`)
	slackIDAfter = regexp.MustCompile(`^(.+) \(([CDGUW][A-Z0-9]*[0-9][A-Z0-9]*)\)$`)
)

// slackName is a channel or member as a reader knows it: "#trials (C0…)" is
// "#trials", "Ada (U0…)" is "Ada", a bare id is an unnamed channel or an
// unknown member, and anything else is drawn as held.
func slackName(s string) string {
	if m := slackIDAfter.FindStringSubmatch(s); m != nil {
		return m[1]
	}
	if slackID.MatchString(s) {
		if s[0] == 'U' || s[0] == 'W' {
			return unknownMember
		}
		return unnamedChannel
	}
	return s
}

// slackPerson is a member as slackName draws one, a bare id by the name
// names holds for it: a turn heading's, or a sender's elsewhere.
func slackPerson(s string, names map[string]string) string {
	if name := names[s]; name != "" && slackID.MatchString(s) {
		return name
	}
	return slackName(s)
}

// slackDirectory is every member the listed Slack senders name, by id: the
// names a note alone may lack for an id its frontmatter or a mention holds bare.
func slackDirectory(entries []Entry) map[string]string {
	names := map[string]string{}
	for _, e := range entries {
		if m := slackIDAfter.FindStringSubmatch(e.From); m != nil && e.Source == "slack" {
			names[m[2]] = m[1]
		}
	}
	return names
}

// slackShortcode is an emoji as Slack writes one in a message's text,
// ":thumbsup:", a skin tone's suffix ("::skin-tone-2:") a code of its own.
var slackShortcode = regexp.MustCompile(`:[a-z0-9_+-]+:`)

// slackEmoji is a shortcode as its emoji: Slack's own names where GitHub's
// table (goldmark-emoji's, which glamour already links) names it otherwise,
// then that table's ~1,900. A skin tone's code is dropped, its emoji drawn
// plain. A code in neither, a workspace's custom one among them, stays as
// written, which reads, where a wrong glyph would not.
func slackEmoji(code string) (string, bool) {
	if strings.HasPrefix(code, "skin-tone-") {
		return "", true
	}
	if glyph, ok := slackOnly[code]; ok {
		return glyph, true
	}
	if e, ok := githubEmoji.Get(code); ok && e.IsUnicode() {
		return string(e.Unicode), true
	}
	return "", false
}

var (
	githubEmoji = definition.Github()
	slackOnly   = map[string]string{
		"rolling_on_the_floor_laughing": "🤣", "thinking_face": "🤔", "face_with_rolling_eyes": "🙄",
		"simple_smile": "🙂", "large_green_circle": "🟢", "large_yellow_circle": "🟡", "large_orange_circle": "🟠",
		"large_purple_circle": "🟣", "large_brown_circle": "🟤", "white_frowning_face": "☹️", "satellite_antenna": "📡",
		"face_with_raised_eyebrow": "🤨", "smiling_face_with_3_hearts": "🥰", "hugging_face": "🤗", "the_horns": "🤘", "sports_medal": "🏅",
		"black_circle_for_record": "⏺️", "female-technologist": "👩‍💻", "male-technologist": "👨‍💻", "man-cartwheeling": "🤸‍♂️",
	}
)

// slackHeading is a message's heading as note.CaptureNote writes it, the
// picked message at "##" and the rest of its thread at "###": its sender,
// then its instant where the source stated one.
var (
	slackHeading = regexp.MustCompile(`^#{2,3} (.+?)(?:, (\d{4}-\d\d-\d\d \d\d:\d\d:\d\d \S+))?$`)
	threadHeld   = regexp.MustCompile(`^## The thread, \d+ messages? held$`)
)

// slackThread is a Slack note's body as the turns a session's conversation
// draws, in the order they were sent, the picked message drawn as a
// session's prompt is; none where the body holds no message
// heading, which the page then draws as prose. A member the body's headings
// never name is drawn by the name known holds for it.
func slackThread(body string, known map[string]string) ([]shownTurn, error) {
	names := slackUsers(body)
	for id, name := range known {
		if names[id] == "" {
			names[id] = name
		}
	}
	type message struct {
		who    string
		at     time.Time
		words  []string
		picked bool
	}
	var messages []message
	for _, line := range strings.Split(body, "\n") {
		line = okf.TrimFence(line)
		if threadHeld.MatchString(line) {
			continue
		}
		if m := slackHeading.FindStringSubmatch(line); m != nil {
			at, _ := time.Parse("2006-01-02 15:04:05 MST", m[2])
			messages = append(messages, message{who: m[1], at: at, picked: strings.HasPrefix(line, "## ")})
			continue
		}
		if n := len(messages); n > 0 {
			messages[n-1].words = append(messages[n-1].words, line)
		}
	}
	// Read in the order they were sent, the picked one marked where it falls;
	// a message the source gave no instant keeps its place.
	if !slices.ContainsFunc(messages, func(m message) bool { return m.at.IsZero() }) {
		slices.SortStableFunc(messages, func(a, b message) int { return a.at.Compare(b.at) })
	}
	turns := make([]shownTurn, 0, len(messages))
	for _, m := range messages {
		turn := shownTurn{Role: "user", Class: "message", Who: slackPerson(m.who, names), Picked: m.picked}
		if m.picked {
			turn.Class = "person"
		}
		if m.who == "no source named the sender" {
			turn.Who = unknownMember
		}
		if !m.at.IsZero() {
			turn.Stamp, turn.Clock = m.at.UTC().Format(time.RFC3339), m.at.UTC().Format("15:04")
		}
		var err error
		if turn.HTML, err = convert(slackText(strings.TrimSpace(strings.Join(m.words, "\n")), names)); err != nil {
			return nil, err
		}
		turns = append(turns, turn)
	}
	datedClocks(turns)
	return turns, nil
}

// datedClocks puts the day before a turn's clock where it is the first
// turn's or differs from the turn before's, so a thread or a session that
// spans days says so; the rest keep the clock alone.
func datedClocks(turns []shownTurn) {
	now, day := time.Now(), ""
	for i := range turns {
		at, err := time.Parse(time.RFC3339, turns[i].Stamp)
		if err != nil {
			continue
		}
		if d := at.UTC().Format(time.DateOnly); d != day {
			turns[i].Clock, day = web.PrettyDate(at.UTC(), true, now), d
		}
	}
}

// Heading is a hit's title as its row draws it: a message titled by its
// locator (note.subject), which names a Slack channel by id, is untitled.
// The page titles a hit by its row's title first (titled).
func (h Hit) Heading() string     { return heading(h.Title, h.Locator) }
func (p Passage) Heading() string { return heading(p.Title, p.Locator) }

func heading(title, locator string) string {
	if locator != "" && strings.HasSuffix(title, locator) {
		return "Untitled message"
	}
	// As a row's first words read: emoji drawn, emphasis marks gone.
	return withEmoji(plainEmphasis(title))
}

// messageSnippet is a stretch of a captured message's body (Slack's or
// HubSpot's) on one line as a reader reads it: the subject heading (a
// locator, or the title the row already draws) and the held count gone, a
// sender heading as its name and moment, and a Slack message's words as
// slackText reads them.
func messageSnippet(text string, names map[string]string, slack bool) string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(okf.TrimFence(line))
		if line == "" || strings.HasPrefix(line, "# ") || threadHeld.MatchString(line) {
			continue
		}
		m := slackHeading.FindStringSubmatch(line)
		switch {
		case m == nil && slack:
			out = append(out, plainEmphasis(slackText(line, names)))
			continue
		case m == nil:
			out = append(out, line)
			continue
		}
		who := m[1]
		if slack {
			who = slackPerson(who, names)
		}
		if m[1] == "no source named the sender" {
			who = unknownMember
		}
		if at, err := time.Parse("2006-01-02 15:04:05 MST", m[2]); err == nil {
			who += " (" + web.PrettyDate(at.UTC(), true, time.Now()) + ")"
		}
		out = append(out, who+":")
	}
	return strings.Join(out, " ")
}

// slackFacets draws a Slack note's channel as the aside's other links are,
// to the Slack listing narrowed to it by its id where its locator names one,
// and its participants by the names names holds; it answers the fields left
// to draw and the channel's row.
func slackFacets(fields []field, channel string, names map[string]string) ([]field, []property) {
	var rows []property
	fields = slices.DeleteFunc(fields, func(f field) bool {
		if f.Name != "channel" {
			return false
		}
		row := property{Key: "channel", Label: f.Label(), Draw: "link", Value: slackName(f.Value)}
		if channel != "" {
			row.Href = "/slack?" + url.Values{"channel": {channel}}.Encode()
		}
		rows = append(rows, row)
		return true
	})
	for i := range fields {
		fields[i].names = names
	}
	return fields, rows
}
