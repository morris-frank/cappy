package schemas_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/gen/contract/vaultchanges"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// The payload serve writes for vault-changes is the schema's: the fixture
// decodes through the generated bindings, which enforce it, and the corpus
// surface's own value marshals to exactly the fixture's bytes.
func TestVaultChangesPayloadIsTheSchemas(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join("..", "testdata", "vault", "changes.json"))
	if err != nil {
		t.Fatal(err)
	}
	var decoded vaultchanges.VaultChanges
	if err := json.Unmarshal(fixture, &decoded); err != nil {
		t.Fatalf("the fixture is not the schema's: %v", err)
	}
	if len(decoded.Files) != 4 || decoded.Files[1].Source != nil || *decoded.Next == "" {
		t.Fatalf("decoded %+v", decoded)
	}

	at, resumed := time.Date(2026, 11, 14, 9, 30, 0, 0, time.UTC), time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	produced, err := json.Marshal(corpusapp.VaultChangesResult{
		SchemaVersion: 1,
		Since:         decoded.Since,
		Cursor:        decoded.Cursor,
		More:          true,
		Next:          *decoded.Next,
		Files: []corpusapp.VaultChangeFile{
			{Path: "library/Soil carbon.md", Digest: decoded.Files[0].Digest, Data: []byte("a"), Source: "zotero", Kind: "pdf", CapturedAt: &at, Date: "2026-11-01"},
			{Path: "meetings/2026-11-14 Weekly.md", Digest: decoded.Files[1].Digest, Data: []byte("b")},
			{Path: "Slack/2026-11-14 general.md", Digest: decoded.Files[2].Digest, Data: []byte("c"), Source: "slack", Kind: "message", CapturedAt: &at, Date: "2026-11-14"},
			{Path: "sessions/2026-11-30 Soil nitrogen 0f9e8d7c.jsonl", Digest: decoded.Files[3].Digest, Data: []byte("d"), Source: "sessions", Kind: "claude-code", CapturedAt: &resumed, Date: "2026-11-30"},
		},
		Removed: []string{"conversations/slack C1 1.2.md", "news/Old item.md"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var want, got bytes.Buffer
	if err := json.Compact(&want, fixture); err != nil {
		t.Fatal(err)
	}
	if err := json.Compact(&got, produced); err != nil {
		t.Fatal(err)
	}
	if want.String() != got.String() {
		t.Fatalf("the surface writes\n%s\nwhere the fixture is\n%s", got.String(), want.String())
	}
}
