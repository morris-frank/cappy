package zotero

import (
	"net/http"
	"reflect"
	"testing"
)

func TestNewClientDoesNotUseTheUnboundedDefaultClient(t *testing.T) {
	if NewClient("key", "1").httpClient == http.DefaultClient {
		t.Error("NewClient() uses http.DefaultClient; it must carry the httpx policy")
	}
}

// The port reads, and a write would need a method on it first. This pins the
// method set, so adding one is a deliberate edit to a failing test.
func TestTheAPIPortHasNoWriteMethod(t *testing.T) {
	port := reflect.TypeFor[API]()
	var got []string
	for i := range port.NumMethod() {
		got = append(got, port.Method(i).Name)
	}
	if want := []string{"Children", "Collections", "File", "Items", "ItemsByKey", "TopKeys"}; !reflect.DeepEqual(got, want) {
		t.Errorf("API methods = %v, want exactly the six reads %v", got, want)
	}
}

func TestTheKeyIsReadUnderCappysNameAlone(t *testing.T) {
	t.Setenv("CAPPY_ZOTERO_API_KEY", "")
	t.Setenv("ZOTERO_API_KEY", "somebody-elses")
	t.Setenv("CAPPY_ZOTERO_GROUP_ID", "6463098")
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
	if key, _, err := ResolveCredentials(); err == nil {
		t.Errorf("ResolveCredentials() = %q, want no key: ZOTERO_API_KEY is not cappy's to read", key)
	}
}

func TestAGroupIsANumber(t *testing.T) {
	t.Setenv("CAPPY_ZOTERO_API_KEY", "key")
	t.Setenv("CAPPY_ZOTERO_GROUP_ID", "../users/1")
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
	if _, group, err := ResolveCredentials(); err == nil {
		t.Errorf("ResolveCredentials() group = %q, want a refusal of a non-numeric group", group)
	}
}
