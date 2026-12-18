package app

import "strings"

// A paper is drawn as a bibliography entry from what its capture holds:
// title, abstract and the DOI or PMID it is held under, its locator's, and
// its Citation's server, authors, journal and publication date, each read
// from the held record (intake's literature Cite) and drawn only where the
// record states it. No record carries a citation count or h-index, so no
// importance marker weighs one paper over another.

// DOI is the DOI a paper is held under, empty for anything else.
func (e Entry) DOI() string {
	doi, _ := strings.CutPrefix(e.Locator, "literature/doi/")
	if doi == e.Locator {
		return ""
	}
	return doi
}

// PMID is the PubMed id a paper without a DOI is held under.
func (e Entry) PMID() string {
	pmid, _ := strings.CutPrefix(e.Locator, "literature/pmid/")
	if pmid == e.Locator {
		return ""
	}
	return pmid
}
