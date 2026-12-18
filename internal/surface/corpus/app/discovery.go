package app

import (
	"fmt"
	"net/http"
	"strings"

	queryapp "github.com/morris-frank/cappy/internal/query/app"
)

// DiscoveryPath is where a search box asks which values the corpus's filter
// fields take: `GET /discovery` lists every field's, and `?field=&value=`
// one field's a partial value matches under the filter grammar's own match.
// Outside Prefix and not a catalogue row, because it is the search box's
// completion of document-list's answer rather than an operation of its own:
// it reads nothing List did not, as filter's options do not.
const DiscoveryPath = "/discovery"

// discoveryFields are the corpus's filter fields a search box is offered:
// a document's participants, its source, and its kind, the view it is listed
// under.
var discoveryFields = []string{"kind", "participant", "source"}

// DiscoveryResult is the discovery route's payload: each field asked for and
// its values, sorted, never null.
type DiscoveryResult struct {
	SchemaVersion int                 `json:"schemaVersion"`
	Scope         string              `json:"scope"`
	Fields        map[string][]string `json:"fields"`
}

// Discovery answers DiscoveryPath. Its index is built per request from List,
// which answers only what the context's reader may read, so it names no
// participant, source or kind the page would not show that reader; and like
// every route it runs behind Identified wherever the listener knows readers,
// so an unidentified request is that 401 before it is asked anything.
func (a *Answers) Discovery() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		field, value := strings.TrimSpace(query.Get("field")), query.Get("value")
		if field == "" && value != "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "a value is matched against one field: name it as field"})
			return
		}
		entries, err := a.corpus.List(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "the corpus was not read"})
			return
		}
		records := make([]map[string][]string, 0, len(entries))
		for _, entry := range entries {
			records = append(records, map[string][]string{
				"kind":        {viewOf(entry.Source, entry.Locator)},
				"participant": participantValues(entry),
				"source":      entry.SourceLabels(),
			})
		}
		index := queryapp.NewIndex(discoveryFields, records)
		result := DiscoveryResult{SchemaVersion: resultVersion, Scope: scopeOf(r.Context()), Fields: map[string][]string{}}
		if field == "" {
			for _, f := range index.Fields() {
				values, _ := index.Values(f)
				result.Fields[f] = orEmpty(values)
			}
			writeJSON(w, http.StatusOK, result)
			return
		}
		values, known := index.Suggest(field, value)
		if !known {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("%s is not a field here: ask for one of %s", field, strings.Join(discoveryFields, ", "))})
			return
		}
		result.Fields[field] = orEmpty(values)
		writeJSON(w, http.StatusOK, result)
	}
}

// participantValues are entry's participants as the palette offers them: a
// Slack member by the name the note holds, and one known only by its id not
// at all, since an id is never drawn (slack.go) and the name it lacks would
// match nothing.
func participantValues(entry Entry) []string {
	if entry.Source != "slack" {
		return entry.Participants
	}
	var values []string
	for _, p := range entry.Participants {
		if name := slackName(p); name != unknownMember && name != unnamedChannel {
			values = append(values, name)
		}
	}
	return values
}
