package domain

// Lineage is what a purge removes, from seeds — document and capture content
// hashes — outward: every stored document that is a seed or cites a part of
// one taken, and every part those cite, until nothing more joins. Every
// assembly ever stored is reached, not only the newest, and a meeting merged
// from several sources goes whole.
func Lineage(stored []StoredMeeting, seeds []string) (documents []StoredMeeting, parts map[string]Part) {
	hashes := map[string]bool{}
	for _, seed := range seeds {
		hashes[seed] = true
	}
	parts = map[string]Part{}
	taken := make([]bool, len(stored))
	for grew := true; grew; {
		grew = false
		for i, doc := range stored {
			if taken[i] || (!hashes[doc.Hash] && !cites(doc.Meeting, hashes)) {
				continue
			}
			taken[i], grew = true, true
			documents = append(documents, doc)
			for _, part := range doc.Meeting.Parts {
				hashes[part.ContentHash] = true
				parts[part.ContentHash] = part
			}
		}
	}
	return documents, parts
}

func cites(meeting Meeting, hashes map[string]bool) bool {
	for _, part := range meeting.Parts {
		if hashes[part.ContentHash] {
			return true
		}
	}
	return false
}
