package provenance

import (
	"encoding/json"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
)

func TestBuildReadsTheBinaryAndItsVersion(t *testing.T) {
	cases := []struct {
		name          string
		info          *debug.BuildInfo
		tool, version string
	}{
		{"tagged", &debug.BuildInfo{Path: "github.com/morris-frank/cappy/cmd/cappy-corpus", Main: debug.Module{Version: "v0.42.0"}}, "cappy-corpus", "v0.42.0"},
		{"a checkout build names its commit", &debug.BuildInfo{Path: "github.com/morris-frank/cappy/cmd/cappy-worker", Main: debug.Module{Version: "(devel)"}, Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: "0653dd5"}, {Key: "vcs.modified", Value: "true"},
		}}, "cappy-worker", "0653dd5+dirty"},
		{"nothing stamped is dev, never empty", &debug.BuildInfo{Path: "github.com/morris-frank/cappy/cmd/cappy-worker", Main: debug.Module{Version: "(devel)"}}, "cappy-worker", "dev"},
		{"no build info at all", nil, "", "dev"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tool, version := build(tc.info, tc.info != nil)
			if tool != tc.tool || version != tc.version {
				t.Errorf("build() = %q, %q; want %q, %q", tool, version, tc.tool, tc.version)
			}
		})
	}
}

func TestStampedFillsOnlyWhatItKnows(t *testing.T) {
	stamped := Block{Claim: Derived, Model: "m", Inputs: []string{"sha256:a"}}.Stamped()
	if stamped.Version == "" {
		t.Error("Stamped() left Version empty, want the build's version or dev")
	}
	if stamped.Model != "m" || stamped.Claim != Derived || len(stamped.Inputs) != 1 {
		t.Errorf("Stamped() = %+v, changed what the caller set", stamped)
	}
}

func TestPromptIsTheInstructionsHash(t *testing.T) {
	if Prompt("a") == Prompt("b") || !strings.HasPrefix(Prompt("a"), "sha256:") {
		t.Errorf("Prompt() = %q, want a content hash that differs per instruction", Prompt("a"))
	}
}

// A block with nothing but a claim is the smallest true statement, and the
// JSON omits every field nobody knew rather than writing it empty.
func TestJSONOmitsWhatIsUnknown(t *testing.T) {
	encoded, err := json.Marshal(Block{Claim: Derived})
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != `{"claim":"derived"}` {
		t.Errorf("Marshal() = %s", encoded)
	}
}

func TestFieldsAreTheKeysAndNoOthers(t *testing.T) {
	block := Block{Claim: Inferred, Tool: "cappy-corpus", Version: "v1", RunID: "r", Model: "m", PromptVersion: "sha256:p", Inputs: []string{"sha256:i"}, Declined: "why", Converter: "docling"}
	var keys []string
	for _, field := range block.Fields() {
		keys = append(keys, field.Key())
	}
	if !slices.Equal(keys, Keys) {
		t.Errorf("Fields() keys = %v, want Keys %v", keys, Keys)
	}
}
