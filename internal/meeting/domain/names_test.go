package domain_test

import (
	"testing"

	"github.com/morris-frank/cappy/internal/meeting/domain"
)

// Made-up names throughout: the lexicon entries below are invented.
var lexicon = []domain.LexiconEntry{
	{ID: "org:sylvantix", Canonical: "Sylvantix", Kind: domain.LexiconOrganisation},
	{ID: "org:bayro", Canonical: "Bayro", Kind: domain.LexiconOrganisation},
	{ID: "pathogen:fusarix", Canonical: "Fusarix graminum", Kind: domain.LexiconPathogen, Aliases: []string{"Fusarix"}},
	{ID: "crop:triticor", Canonical: "Triticor", Kind: domain.LexiconCrop},
	{ID: "project:quorbel", Canonical: "Quorbelin", Kind: domain.LexiconProject},
	{ID: "person:wendeline", Canonical: "Wendeline Okafor", Kind: domain.LexiconPerson},
}

func spoken(texts ...string) []domain.Utterance {
	out := make([]domain.Utterance, 0, len(texts))
	for _, text := range texts {
		out = append(out, domain.Utterance{Speaker: "Speaker 0", Text: text})
	}
	return out
}

func corrected(t *testing.T, text string) string {
	t.Helper()
	utterances := spoken(text)
	return domain.ApplyNames(utterances, domain.ProposeNames(utterances, lexicon))[0].Text
}

func TestProposeNamesRepairsGarbledRenderings(t *testing.T) {
	for _, tc := range []struct{ said, want string }{
		{"We sent the samples to Silvantix last week.", "We sent the samples to Sylvantix last week."},
		{"Das hat Sil vantix so bestätigt.", "Das hat Sylvantix so bestätigt."},
		{"the trial with Syl vantix went fine", "the trial with Sylvantix went fine"},
		{"Der Befall mit Fusariks graminum war hoch.", "Der Befall mit Fusarix graminum war hoch."},
		{"We talked to Wendeline Okafur yesterday.", "We talked to Wendeline Okafor yesterday."},
		{"Quorbelien is on track.", "Quorbelin is on track."},
	} {
		if got := corrected(t, tc.said); got != tc.want {
			t.Errorf("%q → %q, want %q", tc.said, got, tc.want)
		}
	}
}

// False corrections are worse than misses: none of these may change.
func TestProposeNamesLeavesOrdinaryWordsAlone(t *testing.T) {
	for _, text := range []string{
		"Sylvantix and Bayro both replied.",         // already right
		"by her account the field was dry",          // all common words, phonetically near Bayro
		"Der Bauer hat das Feld gepflügt.",          // a common German word near Bayro
		"The buyer wants a second quote.",           // a common English word near Bayro
		"Quorbelins Zeitplan steht.",                // an inflection of a correct name
		"sylvantix",                                 // case alone is not worth a rewrite
		"We need more data on the trial design.",    // nothing near anything
		"Die Proben kommen am Montag ins Labor.",    // German, nothing near anything
		"that is the thing we said in the meeting.", // stop words only
	} {
		if got := corrected(t, text); got != text {
			t.Errorf("%q was rewritten to %q", text, got)
		}
	}
}

// Two entries answering a span equally well leave it alone.
func TestProposeNamesNeedsAUniqueBestCandidate(t *testing.T) {
	ambiguous := []domain.LexiconEntry{
		{ID: "a", Canonical: "Marvola", Kind: domain.LexiconOrganisation},
		{ID: "b", Canonical: "Marvila", Kind: domain.LexiconOrganisation},
	}
	utterances := spoken("We met Marvala today.")
	if got := domain.ProposeNames(utterances, ambiguous); len(got) != 0 {
		t.Fatalf("ProposeNames() = %+v, want none", got)
	}
}

func TestProposeNamesCarriesProvenance(t *testing.T) {
	utterances := spoken("ok", "Samples went to Silvantix.")
	got := domain.ProposeNames(utterances, lexicon)
	if len(got) != 1 {
		t.Fatalf("ProposeNames() = %+v, want one", got)
	}
	c := got[0]
	if c.Utterance != 1 || c.Original != "Silvantix" || c.Corrected != "Sylvantix" || c.EntryID != "org:sylvantix" || c.Rule != domain.NameRule {
		t.Fatalf("correction = %+v", c)
	}
	if utterances[1].Text[c.Start:c.End] != "Silvantix" {
		t.Fatalf("span = %q", utterances[1].Text[c.Start:c.End])
	}
}

func TestApplyNamesLeavesTheInputUntouched(t *testing.T) {
	utterances := spoken("Samples went to Silvantix.")
	_ = domain.ApplyNames(utterances, domain.ProposeNames(utterances, lexicon))
	if utterances[0].Text != "Samples went to Silvantix." {
		t.Fatalf("input mutated: %q", utterances[0].Text)
	}
}

func TestParticipantLexiconNamesAttendeesByDisplayNameAndAddress(t *testing.T) {
	got := domain.ParticipantLexicon([]domain.Participant{
		{DisplayName: "Wendeline Okafor", Handle: "wendeline.okafor@example.com"},
		{Handle: "gundula.brakenhoff@example.com"},
		{Handle: "info@example.com"},
		{DisplayName: "Speaker 2"},
	})
	canon := map[string]bool{}
	for _, e := range got {
		if e.Kind != domain.LexiconPerson {
			t.Fatalf("entry %+v is not a person", e)
		}
		canon[e.Canonical] = true
	}
	for _, want := range []string{"Wendeline Okafor", "Okafor", "Gundula Brakenhoff", "Brakenhoff"} {
		if !canon[want] {
			t.Errorf("ParticipantLexicon() lacks %q: %+v", want, got)
		}
	}
	for _, not := range []string{"Info", "Speaker 2"} {
		if canon[not] {
			t.Errorf("ParticipantLexicon() holds %q", not)
		}
	}
}

func TestResolveNamesProjectsACopy(t *testing.T) {
	meeting := domain.Meeting{
		Participants: []domain.Participant{{DisplayName: "Gundula Brakenhoff", Handle: "gundula.brakenhoff@example.com"}},
		Utterances:   spoken("Thanks, Gundula Brakenhof, for the samples."),
	}
	resolved, corrections := domain.ResolveNames(meeting, nil)
	if len(corrections) != 1 || resolved.Utterances[0].Text != "Thanks, Gundula Brakenhoff, for the samples." {
		t.Fatalf("ResolveNames() = %q, %+v", resolved.Utterances[0].Text, corrections)
	}
	if meeting.Utterances[0].Text != "Thanks, Gundula Brakenhof, for the samples." {
		t.Fatal("ResolveNames mutated the stored meeting")
	}
}

// Each failure class a run over real history turned up, in made-up words.
func TestProposeNamesLeavesNearMissesOfOtherKindsAlone(t *testing.T) {
	local := []domain.LexiconEntry{
		{ID: "p", Canonical: "Wendeline Okafor", Kind: domain.LexiconPerson},
		{ID: "p#last", Canonical: "Brünnerl", Kind: domain.LexiconPerson},
		{ID: "o", Canonical: "Userl", Kind: domain.LexiconOrganisation},
		{ID: "o2", Canonical: "Marvolagroup", Kind: domain.LexiconOrganisation},
		{ID: "o3", Canonical: "Tasmiro", Kind: domain.LexiconOrganisation},
		{ID: "t", Canonical: "Deep-Probe", Kind: domain.LexiconTerm},
		{ID: "p2", Canonical: "Odalric Ferrey", Kind: domain.LexiconPerson},
	}
	for _, text := range []string{
		"Oder Wendeline. Okafor hat das.",       // a span across punctuation
		"Wendeline, Okafor and the others.",     // the same, with a comma
		"it is the use R l thing",               // single letters merged by spacing
		"We met Brunnerl yesterday.",            // diacritics on one word of a name: maybe somebody else
		"the Marvola group owns land",           // a spacing merge ending in a common word
		"Tasmiro's plan is fine.",               // an apostrophe
		"I'd say tasmira, in lowercase, is odd", // a lowercase single word
		"We need a Deep probe here.",            // a hyphen heard as a space
		"Odalric ferry to mention it.",          // a lowercase word in a person's name
	} {
		utterances := spoken(text)
		if got := domain.ApplyNames(utterances, domain.ProposeNames(utterances, local))[0].Text; got != text {
			t.Errorf("%q was rewritten to %q", text, got)
		}
	}
}
