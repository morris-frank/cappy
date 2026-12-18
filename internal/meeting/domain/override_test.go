package domain_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/meeting/domain"
)

// anchor renders a short label as the content hash an override anchors on. The
// shape is checked, so a two-letter stand-in will not do — and the labels stay
// readable in a failure message, which is why this is not a real digest.
func anchor(label string) string {
	return "sha256:" + strings.Repeat(label, 64/len(label))
}

func override(kind domain.OverrideKind, opts ...func(*domain.Override)) domain.Override {
	o := domain.Override{
		Hash:       anchor("0f"),
		Kind:       kind,
		Anchors:    []string{anchor("aa"), anchor("bb")},
		Reason:     "the callId was reused by the organizer's next standup",
		RecordedAt: time.Date(2026, 8, 20, 8, 0, 0, 0, time.UTC),
		RunID:      "019fda81-83cf-72d1-bd4a-f55b6715f8ae",
	}
	if kind == domain.OverridePrefer {
		o.Anchors = []string{anchor("aa")}
	}
	for _, opt := range opts {
		opt(&o)
	}
	return o
}

func anchors(values ...string) func(*domain.Override) {
	return func(o *domain.Override) { o.Anchors = values }
}

// A reason is optional: the reason a person records a correction is that they
// wanted it, and the record already names who and when.
func TestOverrideWithoutAReasonIsValid(t *testing.T) {
	for _, reason := range []string{"", "   "} {
		if err := override(domain.OverrideLink, func(o *domain.Override) { o.Reason = reason }).Validate(); err != nil {
			t.Errorf("reason %q: got %v, want nil", reason, err)
		}
	}
}

// The absolute: a separate cannot split identical bytes. Identical
// content hashes are byte identity rather than a source's claim, so there is
// nothing there for an operator to be right about.
func TestSeparateCannotSplitIdenticalBytes(t *testing.T) {
	err := override(domain.OverrideSeparate, anchors(anchor("aa"), anchor("aa"))).Validate()
	if !errors.Is(err, domain.ErrOverrideIdenticalBytes) {
		t.Fatalf("got %v, want ErrOverrideIdenticalBytes", err)
	}
}

func TestOverrideValidationRefusesTheRestOfTheMalformedShapes(t *testing.T) {
	tests := []struct {
		name     string
		override domain.Override
		want     error
	}{
		{
			name:     "a kind nothing produces",
			override: override("merge"),
			want:     domain.ErrOverrideKind,
		},
		{
			name:     "link with one anchor",
			override: override(domain.OverrideLink, anchors(anchor("aa"))),
			want:     domain.ErrOverrideAnchors,
		},
		{
			name:     "prefer with two",
			override: override(domain.OverridePrefer, anchors(anchor("aa"), anchor("bb"))),
			want:     domain.ErrOverrideAnchors,
		},
		{
			name:     "link naming one capture twice",
			override: override(domain.OverrideLink, anchors(anchor("aa"), anchor("aa"))),
			want:     domain.ErrOverrideAnchors,
		},
		{
			// A bare digest matches no capture, so the override would do
			// nothing at all — silently, which is the one outcome an operator
			// has no way to see.
			name:     "an anchor that is nearly a hash",
			override: override(domain.OverrideLink, anchors(strings.Repeat("aa", 32), anchor("bb"))),
			want:     domain.ErrOverrideAnchorShape,
		},
		{
			name:     "a truncated hash",
			override: override(domain.OverrideLink, anchors("sha256:aabb", anchor("bb"))),
			want:     domain.ErrOverrideAnchorShape,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := test.override.Validate(); !errors.Is(err, test.want) {
				t.Fatalf("got %v, want %v", err, test.want)
			}
		})
	}
}

func TestValidOverridesPass(t *testing.T) {
	for _, kind := range []domain.OverrideKind{domain.OverrideLink, domain.OverrideSeparate, domain.OverridePrefer} {
		if err := override(kind).Validate(); err != nil {
			t.Errorf("%s: %v", kind, err)
		}
	}
}

// The same relation asserted either way round is one relation, or an operator
// separating B from A would record a second belief identical to the first.
func TestRelationIgnoresAnchorOrder(t *testing.T) {
	forward := override(domain.OverrideSeparate, anchors(anchor("aa"), anchor("bb")))
	backward := override(domain.OverrideSeparate, anchors(anchor("bb"), anchor("aa")))
	if forward.Relation() != backward.Relation() {
		t.Fatalf("%q and %q are the same assertion", forward.Relation(), backward.Relation())
	}
	if forward.Relation() == override(domain.OverrideLink, anchors(anchor("aa"), anchor("bb"))).Relation() {
		t.Fatal("a link and a separate over the same captures are opposite assertions, not one")
	}
}

func TestInForceDropsWhatALaterRecordRevoked(t *testing.T) {
	first := override(domain.OverrideLink, func(o *domain.Override) { o.Hash = anchor("11") })
	second := override(domain.OverrideSeparate, func(o *domain.Override) {
		o.Hash, o.Revokes = anchor("22"), anchor("11")
	})
	third := override(domain.OverrideLink, func(o *domain.Override) {
		o.Hash, o.Revokes = anchor("33"), anchor("22")
	})

	inForce := domain.InForce([]domain.Override{first, second, third})
	if len(inForce) != 1 || inForce[0].Hash != third.Hash {
		t.Fatalf("in force %v, want only the newest link", hashes(inForce))
	}
}

// A record revoking a hash the store does not hold stands on its own. The
// operator mistyped a hash; that is not a reason for their assertion to vanish
// as well, and an append-only store has no way to tell them it happened.
func TestInForceKeepsARecordWhoseRevocationTargetIsMissing(t *testing.T) {
	stray := override(domain.OverrideLink, func(o *domain.Override) {
		o.Hash, o.Revokes = anchor("11"), anchor("ff")
	})
	if inForce := domain.InForce([]domain.Override{stray}); len(inForce) != 1 {
		t.Fatalf("in force %v, want the record itself", hashes(inForce))
	}
}

func hashes(overrides []domain.Override) []string {
	out := make([]string, 0, len(overrides))
	for _, override := range overrides {
		out = append(out, override.Hash)
	}
	return out
}

func withdrawal(revokes string) domain.Override {
	return override(domain.OverrideWithdraw, anchors(), func(o *domain.Override) {
		o.Hash, o.Revokes = anchor("ee"), revokes
	})
}

// A withdraw asserts nothing of its own: no capture, and always a record it
// takes back, named as a hash.
func TestWithdrawNamesARecordAndNoCapture(t *testing.T) {
	if err := withdrawal(anchor("11")).Validate(); err != nil {
		t.Fatalf("a withdraw of one record: %v", err)
	}
	tests := []struct {
		name     string
		override domain.Override
		want     error
	}{
		{"naming no record", withdrawal(""), domain.ErrOverrideRevokes},
		{"naming a record by a bare digest", withdrawal(strings.Repeat("11", 32)), domain.ErrOverrideRevokes},
		{"naming a capture", func() domain.Override {
			o := withdrawal(anchor("11"))
			o.Anchors = []string{anchor("aa")}
			return o
		}(), domain.ErrOverrideAnchors},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := test.override.Validate(); !errors.Is(err, test.want) {
				t.Fatalf("got %v, want %v", err, test.want)
			}
		})
	}
}

// Two withdraws of two records are two beliefs, not one relation asserted twice.
func TestWithdrawsOfTwoRecordsAreTwoRelations(t *testing.T) {
	if withdrawal(anchor("11")).Relation() == withdrawal(anchor("22")).Relation() {
		t.Fatal("withdrawing two different records collides as one relation")
	}
}
