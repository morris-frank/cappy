// Package keychain reads and writes one generic password in the macOS login
// keychain through /usr/bin/security.
//
// A shell-out, and its gap is this: an item /usr/bin/security writes, as
// Claude Code writes its own, is one only that binary reads back without
// macOS asking whether to allow it — a dialog no daemon can answer — and an
// in-process Security.framework call would raise one and need cgo, which the
// static builds do not carry. The path is pinned rather than looked up, as a
// credential's reader should be, and every call is bounded, so a locked
// keychain is an error rather than a wait.
package keychain

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Item is one generic password, named by its service and account.
type Item struct {
	Service, Account string
	// bin is the security binary, securityBin where empty: a test's fake.
	bin string
}

const (
	securityBin = "/usr/bin/security"
	// notFound is errSecItemNotFound's exit status.
	notFound = 44
	// duplicate is errSecDuplicateItem's: another write created the item
	// between -U's lookup and its add, which a second -U then updates.
	duplicate = 45
	timeout   = 5 * time.Second
	// lineLimit is security -i's stdin line buffer, less headroom; a longer
	// command would be cut mid-argument and write nothing.
	lineLimit = 4096 - 64
)

func (k Item) security() string {
	if k.bin == "" {
		return securityBin
	}
	return k.bin
}

// Read answers found false, and no error, where the item does not exist.
func (k Item) Read(ctx context.Context) (string, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, k.security(), "find-generic-password", "-a", k.Account, "-s", k.Service, "-w").Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == notFound {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("keychain read: %w", err)
	}
	return strings.TrimSuffix(string(out), "\n"), true, nil
}

// Write replaces the item, the value hex-encoded and the command on stdin so
// the value is never in argv — save where the line would overflow, where argv
// is the only write that lands. A duplicate is retried once.
func (k Item) Write(ctx context.Context, value string) error {
	return k.write(ctx, value, false, 2)
}

// WriteAsClaudeCode is the write Claude Code makes of its own items, which
// agentrun's login write-back must not change: the hex quoted like the other
// arguments, and one attempt, a duplicate included.
func (k Item) WriteAsClaudeCode(ctx context.Context, value string) error {
	return k.write(ctx, value, true, 1)
}

func (k Item) write(ctx context.Context, value string, quoteHex bool, attempts int) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	encoded := hex.EncodeToString([]byte(value))
	onLine := encoded
	if quoteHex {
		onLine = quote(encoded)
	}
	line := fmt.Sprintf("add-generic-password -U -a %s -s %s -X %s\n", quote(k.Account), quote(k.Service), onLine)
	var err error
	for range attempts {
		cmd := exec.CommandContext(ctx, k.security(), "-i")
		cmd.Stdin = strings.NewReader(line)
		if len(line) > lineLimit {
			cmd = exec.CommandContext(ctx, k.security(), "add-generic-password", "-U", "-a", k.Account, "-s", k.Service, "-X", encoded)
		}
		var exit *exec.ExitError
		if err = cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() != duplicate {
			break
		}
	}
	if err != nil {
		return fmt.Errorf("keychain write: %w", err)
	}
	return nil
}

// quote makes s one argument of security -i's line, which splits on unquoted
// spaces and reads backslash escapes inside quotes.
func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}
