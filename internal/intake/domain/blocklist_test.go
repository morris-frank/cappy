package domain_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/intake/domain"
)

func TestABlocklistBlocksTheSourceItsDigestNamesAndNoOther(t *testing.T) {
	pepper := []byte("pepper")
	blocked := domain.Source{Kind: domain.SourceKindJamie, Locator: "jamie/meetings/abc"}
	list, err := domain.NewBlocklist(pepper, []string{domain.BlockDigest(pepper, blocked)})
	if err != nil {
		t.Fatal(err)
	}
	if !list.Blocks(blocked) {
		t.Fatal("the listed source is not blocked")
	}
	if list.Blocks(domain.Source{Kind: domain.SourceKindJamie, Locator: "jamie/meetings/abd"}) {
		t.Fatal("an unlisted source is blocked")
	}
}

func TestADigestNamesNothingWithoutItsPepper(t *testing.T) {
	source := domain.Source{Kind: domain.SourceKindJamie, Locator: "jamie/meetings/abc"}
	digest := domain.BlockDigest([]byte("pepper"), source)
	if strings.Contains(digest, "abc") || digest == domain.BlockDigest([]byte("other"), source) {
		t.Fatalf("digest %s is not keyed by its pepper", digest)
	}
	list, err := domain.NewBlocklist([]byte("other"), []string{digest})
	if err != nil {
		t.Fatal(err)
	}
	if list.Blocks(source) {
		t.Fatal("a digest matched under another pepper")
	}
}

func TestEntriesWithoutAPepperAreRefusedAndNoEntriesNeedNone(t *testing.T) {
	if _, err := domain.NewBlocklist(nil, []string{"00"}); !errors.Is(err, domain.ErrNoPepper) {
		t.Fatalf("err = %v, want ErrNoPepper", err)
	}
	list, err := domain.NewBlocklist(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if list.Blocks(domain.Source{Kind: domain.SourceKindJamie, Locator: "x"}) {
		t.Fatal("an empty list blocks")
	}
}
