package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// A transcript Granular files live posts its origin, granular, with no key;
// the meeting it becomes draws that origin as a granular source label on its
// row and its page, source:granular narrows the listing to it, and discovery
// offers granular as a source. The label is the filer's recorded origin and
// nothing read off a filename: a file named for Granular whose filer recorded
// another origin draws none and is not narrowed to.
func TestServeLabelsAGranularFilingByItsRecordedOriginAndNarrowsToIt(t *testing.T) {
	root := clitest.IsolatedStore(t)
	t.Setenv(envVaultDir, t.TempDir())
	dir := t.TempDir()
	// file files body as name with origin confirmed, as the page posts, and
	// is the meeting it became.
	file := func(name, body, origin string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		proposed := meetingapp.TranscriptProposal{Detected: "unknown", Declined: "no OpenRouter key"}
		confirmed := meetingapp.TranscriptProposal{Participants: []string{"Robin Ames"}, Date: "2026-10-27", Origin: origin}
		if said := proposingIntake(root, "").fileFile(t, path, proposed, confirmed); !strings.HasPrefix(said, "filed ") {
			t.Fatalf("file %s said %q, want it filed", name, said)
		}
		hash := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(body)))
		for _, row := range projectedRows(t, root) {
			parts, _ := row["parts"].([]any)
			for _, part := range parts {
				if p, _ := part.(map[string]any); p["contentHash"] == hash {
					meeting, _ := row["meetingHash"].(string)
					return meeting
				}
			}
		}
		t.Fatalf("no meeting holds %s's bytes", name)
		return ""
	}
	granular := file("call.txt", "Robin Ames: the north field\nSam Ode: is wet\n", "granular")
	other := file("granular-export.txt", "Robin Ames: the south field\nSam Ode: is dry\n", "zoom")

	t.Setenv(envAPIOperator, "ada@acme.example")
	addr := startServeWith(t, corpusServeOptions{operator: true})
	label := `<span class="tag" title="The origin its transcript's filer recorded: a label, granting nothing">Granular</span>`
	if status, _, page := pageGet(t, addr, "/show?locator="+granular, ""); status != http.StatusOK || !strings.Contains(page, label) || !strings.Contains(page, "local-file") {
		t.Errorf("the Granular filing's page = %d, want its granular label beside its local-file source:\n%s", status, page)
	}
	if _, _, page := pageGet(t, addr, "/show?locator="+other, ""); strings.Contains(page, label) {
		t.Errorf("a file named for Granular whose filer recorded zoom is labelled granular:\n%s", page)
	}

	status, _, listing := pageGet(t, addr, "/?view=meetings&query="+url.QueryEscape("source:granular"), "")
	if status != http.StatusOK || !strings.Contains(listing, "open="+url.QueryEscape(granular)) || strings.Contains(listing, "open="+url.QueryEscape(other)) {
		t.Errorf("source:granular = %d, want the Granular filing alone:\n%s", status, listing)
	}
	if !strings.Contains(listing, `<span class="row-lead" title="granular">`) {
		t.Errorf("the Granular filing's chip draws no granular label:\n%s", listing)
	}

	status, _, body := pageGet(t, addr, corpusapp.DiscoveryPath+"?field=source&value=gran", "")
	var found corpusapp.DiscoveryResult
	if err := json.Unmarshal([]byte(body), &found); status != http.StatusOK || err != nil || !slices.Equal(found.Fields["source"], []string{"granular"}) {
		t.Errorf("discovery of source:gran = %d %s, want granular offered", status, body)
	}
}
