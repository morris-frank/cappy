package app

import (
	"fmt"
	"testing"
)

// The Filter menu names every participant of a production-sized listing
// (26,000 entries, 5,000 addresses) in one pass over it, not one per
// address: 2026-11-24's per-address scan cost /hubspot 6–14 s.
func BenchmarkParticipantMenuNames(b *testing.B) {
	entries := make([]Entry, 26000)
	for i := range entries {
		address := fmt.Sprintf("person%d@example.com", i%5000)
		entries[i] = Entry{Locator: fmt.Sprint(i), Source: "hubspot", Participants: []string{address}, Names: map[string]string{address: fmt.Sprintf("Person %d", i%5000)}}
	}
	entries = samePeople(entries)
	page := &Page{}
	for b.Loop() {
		menu(entries, page.properties(entries), []string{"participant"}, nil)
	}
}

// samePeople joins the spellings of a production-sized listing's people
// (thousands of names and addresses) without reading each name's words once
// per other name: that cost every listing page over a second.
func BenchmarkSamePeople(b *testing.B) {
	entries := make([]Entry, 26000)
	for i := range entries {
		address := fmt.Sprintf("person%d@example.com", i%5000)
		entries[i] = Entry{
			Locator: fmt.Sprint(i), Participants: []string{address, fmt.Sprintf("p%d@example.org", i%300)},
			Others: []string{fmt.Sprintf("Given%d Surname%d", i%700, i%700)}, Names: map[string]string{address: fmt.Sprintf("Person %d", i%5000)},
		}
	}
	for b.Loop() {
		samePeople(entries)
	}
}
