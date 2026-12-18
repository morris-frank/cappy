package keychain

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// securityAnswer is what the fake security binary answers one call with.
type securityAnswer struct {
	stdout string
	exit   int
}

// fakeSecurity is a stand-in for /usr/bin/security: a script that records each
// call's argv and stdin and answers from a script of answers, so the exit
// statuses Item reads are real *exec.ExitErrors and no Keychain is
// touched.
type fakeSecurity struct{ dir string }

const fakeSecurityScript = `#!/bin/sh
dir=$(dirname "$0")
n=$(cat "$dir/calls" 2>/dev/null || echo 0)
n=$((n + 1))
echo "$n" > "$dir/calls"
printf '%s\n' "$@" > "$dir/argv.$n"
cat > "$dir/stdin.$n"
if [ -f "$dir/stdout.$n" ]; then cat "$dir/stdout.$n"; fi
code=0
if [ -f "$dir/exit.$n" ]; then code=$(cat "$dir/exit.$n"); fi
exit "$code"
`

// newFakeSecurity answers the nth call with answers[n-1], and any call past
// them with exit 0 and nothing.
func newFakeSecurity(t *testing.T, answers ...securityAnswer) (Item, fakeSecurity) {
	t.Helper()

	dir := t.TempDir()
	bin := filepath.Join(dir, "security")
	if err := os.WriteFile(bin, []byte(fakeSecurityScript), 0o700); err != nil {
		t.Fatal(err)
	}
	for i, a := range answers {
		n := strconv.Itoa(i + 1)
		if err := os.WriteFile(filepath.Join(dir, "stdout."+n), []byte(a.stdout), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "exit."+n), []byte(strconv.Itoa(a.exit)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	item := Item{Service: "mario cappy-corpus graph", Account: "tenant/client", bin: bin}
	return item, fakeSecurity{dir: dir}
}

func (f fakeSecurity) calls(t *testing.T) int {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join(f.dir, "calls"))
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// call is the nth call's argv, one argument per element, and its stdin.
func (f fakeSecurity) call(t *testing.T, n int) (argv []string, stdin string) {
	t.Helper()

	rawArgv, err := os.ReadFile(filepath.Join(f.dir, "argv."+strconv.Itoa(n)))
	if err != nil {
		t.Fatal(err)
	}
	rawStdin, err := os.ReadFile(filepath.Join(f.dir, "stdin."+strconv.Itoa(n)))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(rawArgv), "\n"), "\n"), string(rawStdin)
}

func TestKeychainReadAsksForTheItemsPasswordAndTrimsOneNewline(t *testing.T) {
	item, fake := newFakeSecurity(t, securityAnswer{stdout: "refresh-token\n"})

	token, found, err := item.Read(t.Context())
	if err != nil || !found || token != "refresh-token" {
		t.Fatalf("Read() = %q, %v, %v, want the token, found, no error", token, found, err)
	}
	argv, _ := fake.call(t, 1)
	want := []string{"find-generic-password", "-a", "tenant/client", "-s", "mario cappy-corpus graph", "-w"}
	if strings.Join(argv, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("argv = %q, want %q", argv, want)
	}
}

// errSecItemNotFound is nobody having signed in: found false and no error,
// which a token store turns into signed out.
func TestKeychainReadOfAMissingItemIsNotFoundAndNoError(t *testing.T) {
	item, _ := newFakeSecurity(t, securityAnswer{exit: notFound})

	token, found, err := item.Read(t.Context())
	if err != nil || found || token != "" {
		t.Fatalf("Read() = %q, %v, %v, want not found and no error", token, found, err)
	}
}

func TestKeychainReadOfAnyOtherFailureIsAnError(t *testing.T) {
	item, _ := newFakeSecurity(t, securityAnswer{exit: 51})

	if _, found, err := item.Read(t.Context()); err == nil || found {
		t.Fatalf("Read() = found %v, error %v, want a keychain read error", found, err)
	} else if !strings.Contains(err.Error(), "keychain read") {
		t.Errorf("error = %v, want it to say the keychain read failed", err)
	}
}

// The token is on stdin, hex-encoded, and never in argv, where any process on
// the machine could read it.
func TestKeychainWriteKeepsTheTokenOutOfArgv(t *testing.T) {
	item, fake := newFakeSecurity(t)
	const token = "0.AAAA-rotated refresh \"token\""

	if err := item.Write(t.Context(), token); err != nil {
		t.Fatalf("Write() error = %v, want nil", err)
	}
	if n := fake.calls(t); n != 1 {
		t.Fatalf("security ran %d times, want once", n)
	}
	argv, stdin := fake.call(t, 1)
	if len(argv) != 1 || argv[0] != "-i" {
		t.Errorf("argv = %q, want only -i", argv)
	}
	want := `add-generic-password -U -a "tenant/client" -s "mario cappy-corpus graph" -X ` + hex.EncodeToString([]byte(token)) + "\n"
	if stdin != want {
		t.Errorf("stdin = %q, want %q", stdin, want)
	}
}

// errSecDuplicateItem is another write racing -U's lookup and add; one more
// -U updates the item that write made.
func TestKeychainWriteRetriesADuplicateOnce(t *testing.T) {
	item, fake := newFakeSecurity(t, securityAnswer{exit: duplicate}, securityAnswer{})

	if err := item.Write(t.Context(), "token"); err != nil {
		t.Fatalf("Write() error = %v, want the retry to land", err)
	}
	if n := fake.calls(t); n != 2 {
		t.Fatalf("security ran %d times, want twice", n)
	}
	_, first := fake.call(t, 1)
	if _, second := fake.call(t, 2); second != first {
		t.Errorf("the retry wrote %q, want the same line as the first, %q", second, first)
	}
}

func TestKeychainWriteGivesUpAfterASecondDuplicate(t *testing.T) {
	item, fake := newFakeSecurity(t,
		securityAnswer{exit: duplicate}, securityAnswer{exit: duplicate}, securityAnswer{})

	if err := item.Write(t.Context(), "token"); err == nil || !strings.Contains(err.Error(), "keychain write") {
		t.Fatalf("Write() error = %v, want a keychain write error", err)
	}
	if n := fake.calls(t); n != 2 {
		t.Errorf("security ran %d times, want twice and no more", n)
	}
}

func TestKeychainWriteDoesNotRetryAnotherFailure(t *testing.T) {
	item, fake := newFakeSecurity(t, securityAnswer{exit: 1}, securityAnswer{})

	if err := item.Write(t.Context(), "token"); err == nil {
		t.Fatal("Write() error = nil, want the failure reported")
	}
	if n := fake.calls(t); n != 1 {
		t.Errorf("security ran %d times, want once", n)
	}
}

// A line past security -i's buffer would be cut short and write a truncated
// token, so a token that long goes in argv: the only write that lands.
func TestKeychainWriteOfAnOverlongLineFallsBackToArgv(t *testing.T) {
	item, fake := newFakeSecurity(t)
	token := strings.Repeat("t", lineLimit/2)

	if err := item.Write(t.Context(), token); err != nil {
		t.Fatalf("Write() error = %v, want nil", err)
	}
	argv, stdin := fake.call(t, 1)
	want := []string{"add-generic-password", "-U", "-a", "tenant/client", "-s", "mario cappy-corpus graph", "-X", hex.EncodeToString([]byte(token))}
	if strings.Join(argv, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("argv = %q, want the write in argv", argv)
	}
	if stdin != "" {
		t.Errorf("stdin = %q, want nothing on it", stdin)
	}
}

// security -i splits its line on unquoted spaces and reads backslash escapes
// inside quotes, so an account or service is one argument whatever it holds.
func TestQuote(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"", `""`},
		{"tenant/client", `"tenant/client"`},
		{"mario cappy-corpus graph", `"mario cappy-corpus graph"`},
		{`say "hi"`, `"say \"hi\""`},
		{`C:\dir`, `"C:\\dir"`},
		{`\"`, `"\\\""`},
		{`trailing\`, `"trailing\\"`},
	} {
		if got := quote(tc.in); got != tc.want {
			t.Errorf("quote(%q) = %s, want %s", tc.in, got, tc.want)
		}
	}
}

// Claude Code's form quotes the hex as it writes its own items, so the login
// write-back agentrun makes is the line Claude Code would have written.
func TestKeychainWriteAsClaudeCodeQuotesTheHex(t *testing.T) {
	item, fake := newFakeSecurity(t)
	const login = `{"claudeAiOauth":{"refreshToken":"r"}}`

	if err := item.WriteAsClaudeCode(t.Context(), login); err != nil {
		t.Fatalf("WriteAsClaudeCode() error = %v, want nil", err)
	}
	argv, stdin := fake.call(t, 1)
	if len(argv) != 1 || argv[0] != "-i" {
		t.Errorf("argv = %q, want only -i", argv)
	}
	want := `add-generic-password -U -a "tenant/client" -s "mario cappy-corpus graph" -X "` + hex.EncodeToString([]byte(login)) + "\"\n"
	if stdin != want {
		t.Errorf("stdin = %q, want %q", stdin, want)
	}
}

// Claude Code's form makes one attempt, a duplicate included.
func TestKeychainWriteAsClaudeCodeDoesNotRetryADuplicate(t *testing.T) {
	item, fake := newFakeSecurity(t, securityAnswer{exit: duplicate}, securityAnswer{})

	if err := item.WriteAsClaudeCode(t.Context(), "login"); err == nil || !strings.Contains(err.Error(), "keychain write") {
		t.Fatalf("WriteAsClaudeCode() error = %v, want a keychain write error", err)
	}
	if n := fake.calls(t); n != 1 {
		t.Errorf("security ran %d times, want once", n)
	}
}

func TestKeychainWriteAsClaudeCodeOfAnOverlongLineFallsBackToArgv(t *testing.T) {
	item, fake := newFakeSecurity(t)
	login := strings.Repeat("t", lineLimit/2)

	if err := item.WriteAsClaudeCode(t.Context(), login); err != nil {
		t.Fatalf("WriteAsClaudeCode() error = %v, want nil", err)
	}
	argv, stdin := fake.call(t, 1)
	want := []string{"add-generic-password", "-U", "-a", "tenant/client", "-s", "mario cappy-corpus graph", "-X", hex.EncodeToString([]byte(login))}
	if strings.Join(argv, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("argv = %q, want the write in argv", argv)
	}
	if stdin != "" {
		t.Errorf("stdin = %q, want nothing on it", stdin)
	}
}
