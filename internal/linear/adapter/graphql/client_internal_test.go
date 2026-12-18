// This test is in the package because the thing it asserts is a value on an
// unexported client field, which is the whole of the "never http.DefaultClient"
// rule.
package graphql

import (
	"net/http"
	"testing"
)

func TestNewDoesNotUseTheUnboundedDefaultClient(t *testing.T) {
	// http.DefaultClient has no timeout of any kind: a tracker that accepts a
	// connection and never answers would hang the save that triggered it.
	if New("key", "ENG").httpClient == http.DefaultClient {
		t.Fatal("the adapter holds http.DefaultClient")
	}
}
