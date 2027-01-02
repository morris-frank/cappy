package domain

import (
	"testing"
	"time"
)

func turn(speaker, text string, start, end int) Utterance {
	return Utterance{Speaker: speaker, Text: text, Timed: true, Start: time.Duration(start) * time.Second, End: time.Duration(end) * time.Second}
}

var trio = []Participant{
	{DisplayName: "Ada Fenwick", Handle: "ada@example.org"},
	{DisplayName: "Bruno Kessler", Handle: "bruno@example.org"},
	{DisplayName: "Cleo Marsh", Handle: "cleo@example.org"},
}

func byLabel(got []SpeakerInference) map[string]SpeakerInference {
	out := map[string]SpeakerInference{}
	for _, inference := range got {
		out[inference.Label] = inference
	}
	return out
}

func TestSelfIntroductionAndAddressNameUnnamedLabels(t *testing.T) {
	turns := []Utterance{
		turn("Speaker 0", "Hi everyone, this is Ada, shall we start?", 0, 5),
		turn("Speaker 1", "Ja, hallo, ich bin Bruno.", 5, 8),
		turn("Speaker 0", "Great. What do you think about the trial, Bruno?", 8, 12),
		turn("Speaker 1", "Looks fine to me.", 12, 15),
		turn("Speaker 2", "Thanks, Bruno.", 15, 17),
	}
	got := byLabel(InferSpeakers(trio, turns, nil))
	if a := got["Speaker 0"]; a.Handle != "ada@example.org" || a.Rule != InferredBySelfIntroduction {
		t.Fatalf("Speaker 0 = %+v", a)
	}
	if b := got["Speaker 1"]; b.Handle != "bruno@example.org" || len(b.Evidence) < 2 {
		t.Fatalf("Speaker 1 = %+v", b)
	}
	if _, ok := got["Speaker 2"]; ok {
		t.Fatalf("Speaker 2 has no evidence but was named: %+v", got["Speaker 2"])
	}
}

func TestConflictingCuesAndSharedAttendeeStayUnnamed(t *testing.T) {
	turns := []Utterance{
		turn("Speaker 0", "I'm Ada.", 0, 2),
		turn("Speaker 1", "I'm Ada, too, apparently.", 2, 4),
		turn("Speaker 2", "Hier ist Cleo.", 4, 6),
		turn("Speaker 3", "Hi, I'm Bruno here, who's my co-founder.", 6, 7),
		turn("Speaker 2", "Ich bin Bruno.", 6, 8),
	}
	if got := InferSpeakers(trio, turns, nil); len(got) != 0 {
		t.Fatalf("want nothing named, got %+v", got)
	}
}

func TestANamedLabelKeepsItsAttendee(t *testing.T) {
	turns := []Utterance{
		turn("Ada Fenwick", "Hello.", 0, 2),
		turn("Speaker 0", "I'm Ada.", 2, 4),
	}
	if got := InferSpeakers(trio, turns, nil); len(got) != 0 {
		t.Fatalf("an attendee already speaking by name was given to a placeholder: %+v", got)
	}
}

func TestPooledLabelsAndASourceNamedLabelNameNobody(t *testing.T) {
	pair := trio[:2]
	turns := []Utterance{
		turn("Unknown", "I'm Bruno.", 0, 3),
		turn("Speaker -1", "Ich bin Bruno.", 3, 5),
		turn("Ada Fenwick", "Hi.", 5, 7),
	}
	if got := InferSpeakers(pair, turns, nil); len(got) != 0 {
		t.Fatalf("a pooled label, or a second label beside a source's named one, was named: %+v", got)
	}
}

func TestEliminationNeverNamesWhomTheLabelAddressed(t *testing.T) {
	pair := trio[:2]
	turns := []Utterance{
		turn("Speaker 0", "Morning. I'm Bruno.", 0, 3),
		turn("Speaker 1", "Morning. I think, thanks Ada for the slides, we go on with the plan as agreed last week.", 3, 9),
	}
	if got := byLabel(InferSpeakers(pair, turns, nil)); got["Speaker 1"].Label != "" {
		t.Fatalf("Speaker 1 = %+v", got["Speaker 1"])
	}
}

func TestTwoAttendeesTwoLabelsResolveByElimination(t *testing.T) {
	pair := trio[:2]
	turns := []Utterance{
		turn("Speaker 0", "Morning. I'm Bruno.", 0, 3),
		turn("Speaker 1", "Morning!", 3, 5),
	}
	got := byLabel(InferSpeakers(pair, turns, nil))
	if a := got["Speaker 1"]; a.Handle != "ada@example.org" || a.Rule != InferredByElimination {
		t.Fatalf("Speaker 1 = %+v", a)
	}
}

func TestLabelsTransferFromANamedTranscriptOfTheSameCall(t *testing.T) {
	// The same call heard by two recorders, the second one starting 7s late.
	canonical := []Utterance{
		turn("Speaker 0", "we should sample the north field before the rain comes", 10, 20),
		turn("Speaker 1", "agreed and the south plots can wait until next week", 20, 30),
		turn("Speaker 0", "then I book the courier for tuesday morning", 30, 38),
		turn("Speaker 1", "fine send me the tracking number please", 38, 45),
		turn("Speaker 0", "will do and I copy the lab as well", 45, 52),
		turn("Speaker 1", "perfect that closes it for today", 52, 60),
	}
	named := []Utterance{
		turn("Ada Fenwick", "we should sample the north field before the rain comes", 3, 13),
		turn("Cleo Marsh", "agreed and the south plots can wait until next week", 13, 23),
		turn("Ada Fenwick", "then I book the courier for tuesday morning", 23, 31),
		turn("Cleo Marsh", "fine send me the tracking number please", 31, 38),
		turn("Ada Fenwick", "will do and I copy the lab as well", 38, 45),
		turn("Cleo Marsh", "perfect that closes it for today", 45, 53),
	}
	got := byLabel(InferSpeakers(trio, canonical, []OtherTranscript{{ContentHash: "sha256:other", Utterances: named}}))
	if a := got["Speaker 0"]; a.Name != "Ada Fenwick" || a.Handle != "ada@example.org" || a.Rule != InferredByOtherTranscript || a.Evidence[0] != "sha256:other" {
		t.Fatalf("Speaker 0 = %+v", a)
	}
	if c := got["Speaker 1"]; c.Name != "Cleo Marsh" || c.Confidence < 0.8 {
		t.Fatalf("Speaker 1 = %+v", c)
	}
}

func TestTransferDeclinesWithoutAClearAlignment(t *testing.T) {
	canonical := []Utterance{turn("Speaker 0", "completely different words here", 0, 10)}
	named := []Utterance{turn("Ada Fenwick", "nothing in common at all", 0, 10)}
	if got := InferSpeakers(trio, canonical, []OtherTranscript{{Utterances: named}}); len(got) != 0 {
		t.Fatalf("want nothing, got %+v", got)
	}
}

func TestARosterListingOnePersonTwiceIsOneAttendee(t *testing.T) {
	roster := []Participant{{DisplayName: "Ada F"}, {Handle: "ada@example.org"}}
	turns := []Utterance{
		turn("Ada F", "Hello.", 0, 2),
		turn("Speaker 0", "Hi.", 2, 4),
	}
	if got := InferSpeakers(roster, turns, nil); len(got) != 0 {
		t.Fatalf("one person listed twice left a second attendee to eliminate to: %+v", got)
	}
}

func TestOneTurnIsOneVote(t *testing.T) {
	turns := []Utterance{
		turn("Speaker 0", "Thanks, Bruno.", 0, 2),
		turn("Speaker 1", "Sure.", 2, 4),
	}
	if got := InferSpeakers(trio, turns, nil); len(got) != 0 {
		t.Fatalf("a single addressing turn named a label: %+v", got)
	}
}

func TestAssemblyInfersFromTheOtherTranscriptAndKeepsTheLabels(t *testing.T) {
	when := time.Date(2026, 8, 4, 9, 30, 0, 0, time.UTC)
	call := func(hash, source string, turns []Utterance) Capture {
		return Capture{
			IntakeID: "intake-" + hash, SourceKind: source, Kind: KindTranscript, ContentHash: "sha256:" + hash,
			PairKey: "pair-1", OccurredAt: when, OccurredAtSource: DateSourceProvided, OccurredAtPrecision: DatePrecisionDateTime,
			Participants: trio, Utterances: turns,
		}
	}
	lines := []string{
		"we should sample the north field before the rain comes",
		"agreed and the south plots can wait until next week",
		"then I book the courier for tuesday morning",
		"fine send me the tracking number please",
	}
	var unnamed, named []Utterance
	for i, line := range lines {
		unnamed = append(unnamed, turn([]string{"Speaker 1", "Speaker 2"}[i%2], line, 10*i, 10*i+9))
		named = append(named, turn([]string{"Ada Fenwick", "Cleo Marsh"}[i%2], line, 10*i+4, 10*i+13))
	}
	meetings := Assemble([]Capture{call("a", sourceTeams, unnamed), call("b", sourceJamie, named)}, nil, time.UTC)
	if len(meetings) != 1 {
		t.Fatalf("want one meeting, got %d", len(meetings))
	}
	m := meetings[0]
	if m.Utterances[0].Speaker != "Speaker 1" {
		t.Fatalf("the capture's label was overwritten: %q", m.Utterances[0].Speaker)
	}
	got := byLabel(m.SpeakerInferences)
	if a := got["Speaker 1"]; a.Handle != "ada@example.org" || a.Evidence[0] != "sha256:b" {
		t.Fatalf("Speaker 1 = %+v", a)
	}
}
