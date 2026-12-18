package contract

import (
	"encoding/json"
	"fmt"

	gen "github.com/morris-frank/cappy/internal/gen/contract/meeting"
	"github.com/morris-frank/cappy/internal/meeting/domain"
)

// storedDocument is a meeting document as it is read back rather than as this
// release writes it.
//
// A defined type over the generated struct, which drops the generated
// UnmarshalJSON along with it — deliberately, because that method is the
// *writer's* gate: it insists on version 2 and on every field version 2
// requires, and the store is full of version-1 documents that no longer have a
// producer to rewrite them. The nested types keep their own methods, so a
// part's content hash, a participant's required name and every enum are still
// checked exactly as before; what is skipped is the version and the top-level
// required list, and Decode replaces both with what a reader actually needs.
type storedDocument gen.MeetingDocument

// Decode reads one stored document into the shape the index projects, whatever
// version wrote it. hash is the document's own content hash, which the document
// cannot contain and the store knows.
func Decode(hash string, data []byte) (domain.StoredMeeting, error) {
	var document storedDocument
	if err := json.Unmarshal(data, &document); err != nil {
		return domain.StoredMeeting{}, fmt.Errorf("meeting: decode document: %w", err)
	}

	meeting, err := FromDocument(gen.MeetingDocument(document))
	if err != nil {
		return domain.StoredMeeting{}, err
	}

	// The two lists every version has required. Checked because the lenient
	// unmarshal above no longer does, and because a row with no parts would be
	// a meeting resting on nothing — the one shape the index must not invent.
	if len(document.Parts) == 0 {
		return domain.StoredMeeting{}, fmt.Errorf("meeting: document holds no parts")
	}
	if len(document.Sources) == 0 {
		return domain.StoredMeeting{}, fmt.Errorf("meeting: document names no sources")
	}

	return domain.StoredMeeting{
		Hash:    hash,
		Version: document.SchemaVersion,
		Meeting: meeting,
	}, nil
}
