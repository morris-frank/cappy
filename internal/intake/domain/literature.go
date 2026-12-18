package domain

import "strings"

// fullTextSuffix ends a SourceKindLiterature locator naming a paper's full
// text, held beside the paper's record under the paper's own locator.
const fullTextSuffix = "/fulltext"

// FullTextLocator names the full text of the paper paper locates.
func FullTextLocator(paper string) string { return paper + fullTextSuffix }

// PaperOfFullText is the locator of the paper whose full text locator names,
// and false for any locator FullTextLocator did not make.
func PaperOfFullText(locator string) (string, bool) {
	paper, ok := strings.CutSuffix(locator, fullTextSuffix)
	return paper, ok && paper != ""
}
