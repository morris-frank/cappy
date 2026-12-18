package secrets_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/secrets"
)

func TestResolve_FromEnv(t *testing.T) {
	t.Setenv("CAPPY_TEST_KEY", "from-env")

	value, err := secrets.Resolve("CAPPY_TEST_KEY")
	if err != nil {
		t.Fatalf("Resolve() error = %v, want nil", err)
	}
	if value != "from-env" {
		t.Errorf("Resolve() = %q, want %q", value, "from-env")
	}
}

func TestResolve_FromDotEnvInCwd(t *testing.T) {
	withDotEnvCwd(t, "CAPPY_TEST_KEY=from-dotenv\n")

	value, err := secrets.Resolve("CAPPY_TEST_KEY")
	if err != nil {
		t.Fatalf("Resolve() error = %v, want nil", err)
	}
	if value != "from-dotenv" {
		t.Errorf("Resolve() = %q, want %q", value, "from-dotenv")
	}
}

func TestResolve_EnvWinsOverDotEnv(t *testing.T) {
	withDotEnvCwd(t, "CAPPY_TEST_KEY=from-dotenv\n")
	t.Setenv("CAPPY_TEST_KEY", "from-env")

	value, err := secrets.Resolve("CAPPY_TEST_KEY")
	if err != nil {
		t.Fatalf("Resolve() error = %v, want nil", err)
	}
	if value != "from-env" {
		t.Errorf("Resolve() = %q, want env to win over .env", value)
	}
}

func TestResolve_FirstMatchingNameWins(t *testing.T) {
	t.Setenv("CAPPY_TEST_KEY_SPECIFIC", "specific")
	t.Setenv("CAPPY_TEST_KEY_GENERIC", "generic")

	value, err := secrets.Resolve("CAPPY_TEST_KEY_SPECIFIC", "CAPPY_TEST_KEY_GENERIC")
	if err != nil {
		t.Fatalf("Resolve() error = %v, want nil", err)
	}
	if value != "specific" {
		t.Errorf("Resolve() = %q, want the first listed name to win", value)
	}
}

func TestResolve_NotFound(t *testing.T) {
	_, err := secrets.Resolve("CAPPY_TEST_KEY_DOES_NOT_EXIST")
	if err == nil {
		t.Error("Resolve() error = nil, want an error")
	}
}

// withDotEnvCwd writes a .env file with the given content into a fresh temp
// directory, chdirs into it for the duration of the test, and restores the
// original working directory afterward.
func withDotEnvCwd(t *testing.T, content string) {
	t.Helper()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("Chdir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(cwd) })
}
