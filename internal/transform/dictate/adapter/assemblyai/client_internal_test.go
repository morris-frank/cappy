// Package-internal test file: asserting which client New picked needs the
// unexported field, and the alternative — proving boundedness against a
// server that never answers — depends on the test server noticing a
// disconnect it is not obliged to notice.
package assemblyai

import (
	"net/http"
	"testing"
)

func TestNewDoesNotUseTheUnboundedDefaultClient(t *testing.T) {
	// http.DefaultClient has no timeout of any kind, so a provider that
	// accepted the connection and then went quiet would hang cappy forever —
	// with no output, on a call the user had already paid for.
	if New("key").httpClient == http.DefaultClient {
		t.Error("New() uses http.DefaultClient; it must carry the httpx policy")
	}
}
