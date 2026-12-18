package app

import (
	"context"
	"crypto/sha256"
	"fmt"

	"github.com/morris-frank/cappy/internal/intake/domain"
)

// Redactor removes every secret its rules find from a session's JSONL,
// returning bytes that are still JSONL and what it removed. Implemented by
// internal/intake/adapter/redact, over gitleaks.
//
// An error names a line and never a finding: the words it would quote are the
// ones this port exists so nobody keeps.
type Redactor interface {
	Redact(ctx context.Context, jsonl []byte) ([]byte, domain.Redaction, error)
}

// RedactSession is the one door an agent session passes through into custody,
// and the exception to intake immutability: what is held is the redaction and
// never the bytes as received, which are a copy of whatever the agent read —
// a token pasted into a prompt, a key a tool printed (operator decision,
// 2026-09-25). A local file's sidecar takes the redacted bytes' identity as
// its contentHash, so two captures of one session still join on it.
//
// A redaction that failed returns no bytes at all. Keeping the raw session
// because its redaction did not finish is the one outcome this refuses.
func RedactSession(ctx context.Context, r Redactor, raw []byte, sidecar *domain.SessionCapture) ([]byte, error) {
	local := sidecar.Capture.Local
	if local == nil {
		return nil, fmt.Errorf("redact session %s: a %s capture holds nothing to redact", sidecar.SessionID, sidecar.Capture.Source)
	}
	held, redaction, err := r.Redact(ctx, raw)
	if err != nil {
		return nil, fmt.Errorf("redact session %s: %w", sidecar.SessionID, err)
	}
	local.Redaction = redaction
	local.ContentHash = fmt.Sprintf("sha256:%x", sha256.Sum256(held))
	return held, nil
}
