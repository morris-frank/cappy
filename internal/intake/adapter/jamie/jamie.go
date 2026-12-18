// Package jamie captures the meetings recorded with Jamie (meetjamie.ai) into
// cappy's custody, and reads only.
//
// Custody per meeting is meetings.get's answer exactly as Jamie sent it,
// fetched once: a meeting held is never asked for again unless the operator
// names it (`capture pull jamie --refetch`), so an edit in Jamie after capture
// is not followed. The transcript inside it is the meeting's
// words, read by Turns; its readers are its participants' addresses.
//
// A personal key reads through Jamie's /me routes, a workspace key, every
// member's meetings, through its /workspace routes (Client).
package jamie

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/intake/domain"
)

// MediaType is what a meeting's bytes are filed under: Jamie's own JSON, named
// by cappy since Jamie states none.
const MediaType = "application/vnd.meetjamie.meeting+json"

// KindTranscript is the artifact kind a meeting is held as: its bytes carry
// the transcript the meeting projection reads.
const KindTranscript = "transcript"

// Model is whose model a task Jamie extracted is attributed to. Jamie names
// no model or version, so the attribution is to Jamie's as a whole.
const Model = "meetjamie.ai"

// API is what the connector asks Jamie, and both methods are GETs.
type API interface {
	Meetings(ctx context.Context, cursor string, since time.Time) (Page, error)
	Meeting(ctx context.Context, id string) (json.RawMessage, error)
}

// Locator names a meeting in custody.
func Locator(id string) string { return "jamie/meetings/" + id }

// Fetched is one meeting newly read: its bytes, as Jamie answered them.
type Fetched struct {
	ID   string
	Body json.RawMessage
}

// Sweep is what one pass found.
type Sweep struct {
	Meetings []Fetched
	// Listed is how many meetings the listing named, held or not.
	Listed int
	// Newest is the latest startTime the listing named: the watermark the
	// next pass asks from.
	Newest time.Time
}

// Collect lists the meetings the key reads from since, newest first, and fetches
// each that held does not know. It pages until a page brings no unseen
// meeting, or the listing ends: everything older than the first fully held
// page was read by an earlier pass.
//
// A meeting with no endTime is still being recorded and has no transcript
// yet: it is not fetched, since a held meeting is never asked for again, and
// Newest stops at its start so the next pass lists it once it has ended.
func Collect(ctx context.Context, api API, since time.Time, held func(id string) (bool, error)) (Sweep, error) {
	sweep := Sweep{Newest: since}
	var running time.Time
	cursor := ""
	for {
		page, err := api.Meetings(ctx, cursor, since)
		if err != nil {
			return Sweep{}, err
		}
		unseen := 0
		for _, listed := range page.Meetings {
			sweep.Listed++
			if listed.EndTime == nil {
				if running.IsZero() || listed.StartTime.Before(running) {
					running = listed.StartTime
				}
				continue
			}
			if listed.StartTime.After(sweep.Newest) {
				sweep.Newest = listed.StartTime
			}
			known, err := held(listed.ID)
			if err != nil {
				return Sweep{}, err
			}
			if known {
				continue
			}
			unseen++
			body, err := api.Meeting(ctx, listed.ID)
			if err != nil {
				return Sweep{}, err
			}
			sweep.Meetings = append(sweep.Meetings, Fetched{ID: listed.ID, Body: body})
		}
		if unseen == 0 || page.NextCursor == "" {
			if !running.IsZero() && running.Before(sweep.Newest) {
				sweep.Newest = running
			}
			return sweep, nil
		}
		cursor = page.NextCursor
	}
}

// Withdrawn names the held meetings Jamie no longer serves: absent from the
// whole listing, and answered 404 by meetings.get. Absence alone is not
// enough — a key that lost sight of a meeting has not seen it deleted — so
// each absent one is asked for once; a meeting still served is not withdrawn.
func Withdrawn(ctx context.Context, api API, held []string) ([]string, error) {
	listed := map[string]bool{}
	cursor := ""
	for {
		page, err := api.Meetings(ctx, cursor, time.Time{})
		if err != nil {
			return nil, err
		}
		for _, m := range page.Meetings {
			listed[m.ID] = true
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	var gone []string
	for _, id := range held {
		if listed[id] {
			continue
		}
		_, err := api.Meeting(ctx, id)
		var refused *Error
		switch {
		case errors.As(err, &refused) && refused.StatusCode == http.StatusNotFound:
			gone = append(gone, id)
		case err != nil:
			return nil, err
		}
	}
	return gone, nil
}

// Meeting is the part of meetings.get's answer cappy reads. The rest stays
// in the held bytes.
type Meeting struct {
	ID             string        `json:"id"`
	Title          string        `json:"title"`
	GeneratedTitle string        `json:"generatedTitle"`
	StartTime      time.Time     `json:"startTime"`
	Participants   []Participant `json:"participants"`
	Summary        struct {
		Short string `json:"short"`
	} `json:"summary"`
	User struct {
		Email string `json:"email"`
	} `json:"user"`
	Transcript string `json:"transcript"`
	// Tasks are the action items Jamie's model extracted, in Jamie's order;
	// nil where the answer carried no tasks field. meetings.get carries only
	// these three fields of a task: the due date, priority and task id are
	// tasks.list's, which neither it nor the webhook carries, so cappy holds
	// none of them.
	Tasks []Task `json:"tasks"`
}

// Task is one action item as meetings.get states it. Its assignee is null
// where Jamie named nobody.
type Task struct {
	Content   string       `json:"content"`
	Completed bool         `json:"completed"`
	Assignee  *Participant `json:"assignee"`
}

// Participant is one attendee as Jamie names them.
type Participant struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

// Decode reads a meeting's held bytes. One with no id or no start is refused:
// it could be neither recognised nor dated.
func Decode(body []byte) (Meeting, error) {
	var meeting Meeting
	if err := json.Unmarshal(body, &meeting); err != nil {
		return Meeting{}, fmt.Errorf("jamie: decode meeting: %w", err)
	}
	if meeting.ID == "" || meeting.StartTime.IsZero() {
		return Meeting{}, fmt.Errorf("jamie: a meeting needs an id and a startTime")
	}
	return meeting, nil
}

// Association is what the meeting says about itself, as custody records it.
//
// Its participants are the attendee list MayRead reads: an address grants and
// a name never does, so a participant Jamie gives no email is a name alone. The
// user who recorded the meeting is an attendee too, its recorder: what tells
// two people's recordings of one call from one person's restarted one.
func (m Meeting) Association() domain.Association {
	title := m.Title
	if title == "" {
		title = m.GeneratedTitle
	}
	association := domain.Association{
		OccurrenceKey:       Locator(m.ID),
		OccurredAt:          m.StartTime.UTC(),
		OccurredAtSource:    domain.DateSourceProvided,
		OccurredAtPrecision: domain.DatePrecisionDateTime,
		Title:               title,
		Summary:             m.Summary.Short,
	}
	seen := map[string]bool{}
	add := func(name, email string) {
		email = strings.ToLower(strings.TrimSpace(email))
		if email != "" {
			if seen[email] {
				return
			}
			seen[email] = true
		}
		association.Participants = append(association.Participants, domain.Participant{
			DisplayName: Name(name), Handle: email, Role: "attendee",
		})
	}
	for _, p := range m.Participants {
		add(p.Name, p.Email)
	}
	if user := strings.ToLower(strings.TrimSpace(m.User.Email)); user != "" {
		add("", user)
		for i := range association.Participants {
			if association.Participants[i].Handle == user {
				association.Participants[i].Role = "recorder"
			}
		}
	}
	return association
}

// trailingAddress is the ` <someone@example.com>` Jamie appends to a name.
var trailingAddress = regexp.MustCompile(`\s*<[^<>]*@[^<>]*>\s*$`)

// Name is a participant's or speaker's name without the trailing address
// Jamie may append to it.
func Name(raw string) string { return strings.TrimSpace(trailingAddress.ReplaceAllString(raw, "")) }

// Turn is one speaker's turn in a transcript.
type Turn struct {
	Speaker    string
	Start, End time.Duration
	Text       string
}

// turnHeader is the line that times a turn: `###### mm:ss - mm:ss`, an hour
// field before the minutes once a meeting runs past one.
var turnHeader = regexp.MustCompile(`^#{6}\s+(\d+(?::\d{2}){1,2})\s*-\s*(\d+(?::\d{2}){1,2})\s*$`)

// Turns reads Jamie's transcript markdown: a speaker line, a `######` line
// timing the turn (blank lines between them allowed), then what was said, with blank lines between turns. Text
// before the first timed turn has no speaker and is refused, as a transcript
// cappy stored half of is worse than one it refused.
func Turns(transcript string) ([]Turn, error) {
	var lines []string
	scanner := bufio.NewScanner(strings.NewReader(transcript))
	scanner.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for scanner.Scan() {
		lines = append(lines, strings.TrimRight(scanner.Text(), "\r"))
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}

	var turns []Turn
	var text []string
	flush := func() {
		if len(turns) > 0 {
			turns[len(turns)-1].Text = strings.TrimSpace(strings.Join(text, "\n"))
		}
		text = nil
	}
	for i := 0; i < len(lines); i++ {
		// The timing line may follow its speaker directly or after a blank
		// line, as the API answers it.
		next := i + 1
		for next < len(lines) && strings.TrimSpace(lines[next]) == "" {
			next++
		}
		if next < len(lines) && strings.TrimSpace(lines[i]) != "" {
			if match := turnHeader.FindStringSubmatch(strings.TrimSpace(lines[next])); match != nil {
				start, err := clock(match[1])
				if err != nil {
					return nil, err
				}
				end, err := clock(match[2])
				if err != nil {
					return nil, err
				}
				flush()
				turns = append(turns, Turn{Speaker: Name(lines[i]), Start: start, End: end})
				i = next
				continue
			}
		}
		if len(turns) == 0 && strings.TrimSpace(lines[i]) != "" {
			return nil, fmt.Errorf("jamie: transcript line %d comes before any timed turn", i+1)
		}
		text = append(text, lines[i])
	}
	flush()
	return turns, nil
}

// clock reads `mm:ss` or `h:mm:ss`.
func clock(raw string) (time.Duration, error) {
	var total time.Duration
	for _, field := range strings.Split(raw, ":") {
		n, err := strconv.Atoi(field)
		if err != nil {
			return 0, fmt.Errorf("jamie: %q is not a turn time", raw)
		}
		total = total*60 + time.Duration(n)
	}
	return total * time.Second, nil
}
