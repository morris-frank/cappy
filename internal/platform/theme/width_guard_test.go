package theme_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestNoTUIPackageMeasuresLayoutInRunes is the guard on width.go being the one
// set of text utilities. A column counted in runes is a column every wide
// character — CJK, an emoji — pushes a cell out of line, and every copy of
// truncate, padTo and spread there was did exactly that.
//
// It greps rather than lints because the rule is about what a count is *for*:
// depguard sees imports and not calls, and no analyser here can tell a rune
// count laid out as columns from one counting the characters a query holds.
// So the net is the two spellings of a rune count, len([]rune(…)) and
// utf8.RuneCountInString, in every tui package — where every width is layout —
// and a declaration of any of the deleted helpers anywhere under a tui package
// or cmd/, where a copy would come back first. A tui package needing a rune
// count that is not a width counts runes some other way, and says why there.
func TestNoTUIPackageMeasuresLayoutInRunes(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..", "..")
	runeCount := regexp.MustCompile(`len\(\[\]rune\(|utf8\.RuneCountInString\(`)
	helper := regexp.MustCompile(`^func (\([^)]*\) )?(truncate|truncateStyled|padTo|padCells|spread|fit|fitLine|controlsLine|foldTo|stripANSI|justify)\(`)

	walked := 0
	for _, dir := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			slashed := filepath.ToSlash(path)
			tui := strings.Contains(slashed, "/tui/") && !strings.Contains(slashed, "/boundaryfixture/")
			if !tui && dir != "cmd" {
				return nil
			}
			walked++
			body, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for i, line := range strings.Split(string(body), "\n") {
				if tui && runeCount.MatchString(line) {
					t.Errorf("%s:%d measures layout in runes; use theme.Cells, Pad, Truncate or Justify: %s", slashed, i+1, strings.TrimSpace(line))
				}
				if m := helper.FindStringSubmatch(line); m != nil {
					t.Errorf("%s:%d declares %s, a copy of what internal/platform/theme's width.go holds", slashed, i+1, m[2])
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if walked == 0 {
		t.Fatal("the guard walked no file, so it guards nothing")
	}
}
