// Package-internal test file: asserting which client New picked needs the
// unexported field, and the alternative — proving boundedness against a server
// that never answers — depends on the test server noticing a disconnect it is
// not obliged to notice.
package openrouter

import (
	"net/http"
	"testing"
)

func TestNewDoesNotUseTheUnboundedDefaultClient(t *testing.T) {
	// http.DefaultClient has no timeout of any kind, so a provider that
	// accepted the connection and then went quiet would hang cappy forever, on
	// a call the user had already paid for.
	if New("key").httpClient == http.DefaultClient {
		t.Error("New() uses http.DefaultClient; it must carry the httpx policy")
	}
}

func TestSpeakersAreLetteredAsAssemblyAIDid(t *testing.T) {
	for speaker, want := range map[int]string{0: "A", 1: "B", 25: "Z", 26: "AA", 27: "AB"} {
		if got := speakerLabel(&speaker); got != want {
			t.Errorf("speakerLabel(%d) = %q, want %q", speaker, got, want)
		}
	}
	if got := speakerLabel(nil); got != "?" {
		t.Errorf("speakerLabel(nil) = %q, want %q: a word nobody was named for is attributed to no one", got, "?")
	}
}
