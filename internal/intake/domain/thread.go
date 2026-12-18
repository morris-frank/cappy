package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"
)

// ErrNotAMessage is what Words answers for a capture that is a conversation
// but not a message — a huddle's notes are a canvas of HTML, and reading words
// out of markup is deciding what a notes document *is*, which nothing here
// has a contract for.
var ErrNotAMessage = errors.New("not a message cappy reads the words of")

// Message is one captured message's words, as the source sent them, beside
// who the source said sent them and when.
//
// The author and the instant are the sidecar's, never re-read from the bytes:
// the connector recorded both at capture, and a second reading of the same
// fact is a second place it could come out differently.
type Message struct {
	Key    string
	Author string
	// Handle is the author's handle — a Slack user id — where the source gave
	// one, beside the name Author carries.
	Handle string
	At     time.Time
	Text   string
	// Truncated is HubSpot saying it handed over less than the whole text. It
	// is the source's claim and is carried, so a shortened body is never shown
	// as a complete one.
	Truncated bool
}

// Words reads one captured message out of the bytes the source sent, and names
// the thread it belongs to.
//
// The thread is the source's own: HubSpot's conversation thread, which the
// connector recorded as the series, and Slack's `thread_ts` within the channel,
// which is only in the bytes. A Slack message in no thread is a thread of one,
// named by its own ts — which is also the name its replies carry, since a
// parent's `thread_ts` is its own.
func Words(key string, intake Intake, raw []byte) (Message, string, error) {
	if !intake.IsMessage() {
		return Message{}, "", ErrNotAMessage
	}
	from := sender(intake.Association.Participants)
	message := Message{Key: key, At: intake.Association.OccurredAt, Author: from.Captured(), Handle: from.Handle}
	var record struct {
		Text             string `json:"text"`
		TS               string `json:"ts"`
		ThreadTS         string `json:"thread_ts"`
		TruncationStatus string `json:"truncationStatus"`
	}
	if err := json.Unmarshal(raw, &record); err != nil {
		return Message{}, "", fmt.Errorf("decode %s message: %w", intake.Source.Kind, err)
	}
	message.Text = record.Text

	switch intake.Source.Kind {
	case SourceKindSlack:
		thread := record.ThreadTS
		if thread == "" {
			thread = record.TS
		}
		if thread == "" {
			return message, key, nil
		}
		return message, "slack/" + intake.Association.SeriesKey + "/" + thread, nil
	case SourceKindHubSpot:
		// Absent and NOT_TRUNCATED are the two ways of saying the text is whole.
		message.Truncated = record.TruncationStatus != "" && record.TruncationStatus != "NOT_TRUNCATED"
		if intake.Association.SeriesKey == "" {
			return message, key, nil
		}
		return message, "hubspot/" + intake.Association.SeriesKey, nil
	default:
		return Message{}, "", ErrNotAMessage
	}
}

// IsMessage reports whether this capture is one message, which is the one
// kind of conversation capture Words can read.
func (i Intake) IsMessage() bool { return i.Artifact.Kind == "message" }

// Thread orders one thread's messages the way it was written: oldest first,
// the store key breaking a tie so two browses draw one thread identically.
func Thread(messages []Message) []Message {
	ordered := append([]Message(nil), messages...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if !ordered[i].At.Equal(ordered[j].At) {
			return ordered[i].At.Before(ordered[j].At)
		}
		return ordered[i].Key < ordered[j].Key
	})
	return ordered
}

// Said is one capture's words as Words read them and the thread they name:
// the zero Said for a capture that is no message or whose bytes would not read.
type Said struct {
	Message Message
	Thread  string
}

// Threaded hands each row the thread it is in, said being rows' words index
// for index: every message said in the same thread, in Thread's order. A row
// said in no thread is left as it is. Only what is in rows is threaded, so a
// thread is what this reader holds of it, never the source's whole thread.
func Threaded(rows []CaptureRow, said []Said) {
	threads := map[string][]Message{}
	for _, s := range said {
		if s.Thread != "" {
			threads[s.Thread] = append(threads[s.Thread], s.Message)
		}
	}
	for thread, messages := range threads {
		threads[thread] = Thread(messages)
	}
	for i, s := range said {
		if s.Thread != "" {
			rows[i].Thread, rows[i].ThreadID = threads[s.Thread], s.Thread
		}
	}
}

// sender is who the source said sent a message: the first participant it
// named as the sender, by name where it gave one and by handle where not.
func sender(participants []Participant) Party {
	for _, participant := range participants {
		if participant.Role == "sender" {
			return Party{Name: participant.DisplayName, Handle: participant.Handle}
		}
	}
	return Party{}
}
