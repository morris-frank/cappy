package adapter_test

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// listUnder is the "- item" lines directly under the line key ends, read by
// indentation: the manifest is small, and a YAML parser would be a dependency
// for one test.
func listUnder(t *testing.T, manifest, key string) []string {
	t.Helper()
	lines := strings.Split(manifest, "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) != key+":" {
			continue
		}
		var items []string
		for _, next := range lines[i+1:] {
			item, ok := strings.CutPrefix(strings.TrimSpace(next), "- ")
			if !ok {
				break
			}
			items = append(items, item)
		}
		return items
	}
	t.Fatalf("the manifest has no %s", key)
	return nil
}

// The app asks for exactly the scopes its two jobs use: the surface's four
// Web API calls and two events, and n8n's notification workflows. The n8n
// side carries users:read.email — the one exception to the roster-only
// identity rule, merged in with the n8n app.
func TestTheManifestAsksForExactlyWhatTheAppUses(t *testing.T) {
	raw, err := os.ReadFile("manifest.yaml")
	if err != nil {
		t.Fatal(err)
	}
	manifest := string(raw)

	scopes := listUnder(t, manifest, "bot")
	slices.Sort(scopes)
	want := []string{
		"app_mentions:read", "calls:read", "channels:history", "channels:join",
		"channels:read", "chat:write", "chat:write.public", "commands",
		"emoji:read", "files:read", "groups:history", "groups:read",
		"im:history", "im:read", "incoming-webhook", "links:read",
		"lists:read", "mcp:connect", "reactions:write", "remote_files:read",
		"search:read.public", "team:read", "users.profile:read", "users:read",
		"users:read.email",
	}
	if !slices.Equal(scopes, want) {
		t.Errorf("bot scopes = %v, want %v", scopes, want)
	}
	userScopes := listUnder(t, manifest, "user")
	slices.Sort(userScopes)
	wantUser := []string{"calls:read", "channels:history", "channels:read", "files:read", "remote_files:read", "search:read.files"}
	if !slices.Equal(userScopes, wantUser) {
		t.Errorf("user scopes = %v, want %v", userScopes, wantUser)
	}
	if events := listUnder(t, manifest, "bot_events"); !slices.Equal(events, []string{"app_mention", "message.im"}) {
		t.Errorf("events = %v, want app_mention and message.im", events)
	}
	if !strings.Contains(manifest, "socket_mode_enabled: true") {
		t.Error("the manifest does not turn Socket Mode on, so Slack would want a URL to POST to")
	}
	if strings.Contains(manifest, "request_url") {
		t.Error("the manifest names a request URL: an inbound route the surface refuses")
	}
}
