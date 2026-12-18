package main

import (
	"encoding/base64"
	"regexp"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/cli"
)

// isolateGraphToken blanks the handed-in refresh token and every .env that
// could answer for it, so a developer's own sign-in cannot reach the test.
func isolateGraphToken(t *testing.T) {
	t.Helper()

	t.Setenv(envGraphRefreshToken, "")
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
}

func TestGraphTokensIsTheHandedInToken(t *testing.T) {
	isolateGraphToken(t)
	t.Setenv(envGraphRefreshToken, "handed-in")

	store, err := graphTokens()
	if err != nil {
		t.Fatalf("graphTokens() error = %v, want nil", err)
	}
	if token, found, err := store.Read(t.Context()); err != nil || !found || token != "handed-in" {
		t.Errorf("graphTokens().Read() = %q, %v, %v, want the handed-in token", token, found, err)
	}
}

// A rotation is kept for this process: Entra spends the old token on use, so
// the next refresh must present the one it answered with.
func TestHeldTokenKeepsTheRotationInMemory(t *testing.T) {
	held := &heldToken{token: "first"}

	if err := held.Write(t.Context(), "rotated"); err != nil {
		t.Fatalf("Write() error = %v, want nil", err)
	}
	if token, found, _ := held.Read(t.Context()); token != "rotated" || !found {
		t.Errorf("Read() = %q, %v, want the rotation", token, found)
	}
	if _, found, _ := (&heldToken{}).Read(t.Context()); found {
		t.Error("an empty held token reads as found, want signed out")
	}
}

// No token handed in is the operator's environment to fix, on a Mac too:
// exit 4, not a capability failure.
func TestGraphTokensWithNoTokenIsExit4(t *testing.T) {
	isolateGraphToken(t)

	_, err := graphTokens()
	if code := cli.ExitCode(t.Context(), err); code != cli.ExitDependencyUnavailable {
		t.Fatalf("exit = %d (%v), want %d", code, err, cli.ExitDependencyUnavailable)
	}
}

func TestRandomURLSafe(t *testing.T) {
	alphabet := regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	for _, n := range []int{16, 32} {
		first, err := randomURLSafe(n)
		if err != nil {
			t.Fatalf("randomURLSafe(%d) error = %v", n, err)
		}
		if !alphabet.MatchString(first) {
			t.Errorf("randomURLSafe(%d) = %q, want only the URL-safe alphabet, unpadded", n, first)
		}
		if raw, err := base64.RawURLEncoding.DecodeString(first); err != nil || len(raw) != n {
			t.Errorf("randomURLSafe(%d) decodes to %d bytes (%v), want %d", n, len(raw), err, n)
		}
		if second, _ := randomURLSafe(n); second == first {
			t.Errorf("randomURLSafe(%d) answered %q twice", n, first)
		}
	}
}
