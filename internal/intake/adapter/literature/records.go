package literature

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// pubmedArticle is the part of a PubmedArticle the capture reads. The
// ArticleIdList is PubmedData's own, not a reference's.
type pubmedArticle struct {
	PMID  string `xml:"MedlineCitation>PMID"`
	Title struct {
		Inner string `xml:",innerxml"`
	} `xml:"MedlineCitation>Article>ArticleTitle"`
	// Abstract is one AbstractText, or one per section of a structured
	// abstract, each under its Label.
	Abstract []struct {
		Label string `xml:"Label,attr"`
		Inner string `xml:",innerxml"`
	} `xml:"MedlineCitation>Article>Abstract>AbstractText"`
	Locations []articleID `xml:"MedlineCitation>Article>ELocationID"`
	IDs       []articleID `xml:"PubmedData>ArticleIdList>ArticleId"`
	Journal   string      `xml:"MedlineCitation>Article>Journal>Title"`
	PubDate   struct {
		Year        string `xml:"Year"`
		Month       string `xml:"Month"`
		Day         string `xml:"Day"`
		MedlineDate string `xml:"MedlineDate"`
	} `xml:"MedlineCitation>Article>Journal>JournalIssue>PubDate"`
	Authors []struct {
		LastName       string `xml:"LastName"`
		Initials       string `xml:"Initials"`
		CollectiveName string `xml:"CollectiveName"`
	} `xml:"MedlineCitation>Article>AuthorList>Author"`
}

type articleID struct {
	IDType  string `xml:"IdType,attr"`
	EIDType string `xml:"EIdType,attr"`
	Value   string `xml:",chardata"`
}

// pubmedArticles splits an efetch answer into one paper per PubmedArticle,
// each holding the element's own bytes as efetch sent them. A book, which
// PubMed answers as a PubmedBookArticle, is not a paper and is skipped.
func pubmedArticles(data []byte) ([]Paper, error) {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	var papers []Paper
	for {
		start := decoder.InputOffset()
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return papers, nil
		}
		if err != nil {
			return nil, fmt.Errorf("literature: read efetch: %w", err)
		}
		element, ok := token.(xml.StartElement)
		if !ok || element.Name.Local != "PubmedArticle" {
			continue
		}
		var article pubmedArticle
		if err := decoder.DecodeElement(&article, &element); err != nil {
			return nil, fmt.Errorf("literature: decode a PubmedArticle: %w", err)
		}
		if article.PMID == "" {
			return nil, fmt.Errorf("literature: a PubmedArticle without a PMID")
		}
		papers = append(papers, Paper{
			DOI:       article.doi(),
			PMID:      article.PMID,
			Title:     plainText(article.Title.Inner),
			Abstract:  article.abstract(),
			Kind:      KindPubMed,
			MediaType: "application/xml",
			Record:    bytes.TrimSpace(data[start:decoder.InputOffset()]),
		})
	}
}

// Abstract is the abstract a held record of kind carries, read as Paper's is
// at capture: a pubmed-record is one PubmedArticle, a biorxiv-record one
// details entry. Any other kind carries none.
func Abstract(kind string, record []byte) (string, error) {
	switch kind {
	case KindPubMed:
		papers, err := pubmedArticles(record)
		if err != nil {
			return "", err
		}
		if len(papers) != 1 {
			return "", fmt.Errorf("literature: a pubmed-record holds %d articles, want one", len(papers))
		}
		return papers[0].Abstract, nil
	case KindBioRxiv:
		var entry preprintEntry
		if err := json.Unmarshal(record, &entry); err != nil {
			return "", fmt.Errorf("literature: decode a bioRxiv entry: %w", err)
		}
		return plainText(entry.Abstract), nil
	}
	return "", nil
}

// abstract is the article's abstract as plain text, a structured one's
// sections each a paragraph led by its label.
func (a pubmedArticle) abstract() string {
	var sections []string
	for _, text := range a.Abstract {
		section := plainText(text.Inner)
		if text.Label != "" {
			section = text.Label + ": " + section
		}
		sections = append(sections, section)
	}
	return strings.Join(sections, "\n\n")
}

// doi is the DOI PubMed lists the article under, else the one its journal
// gave it as an electronic location.
func (a pubmedArticle) doi() string {
	for _, id := range a.IDs {
		if id.IDType == "doi" {
			return NormalizeDOI(id.Value)
		}
	}
	for _, id := range a.Locations {
		if id.EIDType == "doi" {
			return NormalizeDOI(id.Value)
		}
	}
	return ""
}

// detailsPage is one page of bioRxiv's details API, each entry kept as sent.
type detailsPage struct {
	Messages []struct {
		Count number `json:"count"`
		Total number `json:"total"`
	} `json:"messages"`
	Collection []json.RawMessage `json:"collection"`
}

// number is a count bioRxiv sends as a number in one field and a string in
// the next.
type number int

func (n *number) UnmarshalJSON(data []byte) error {
	value, err := strconv.Atoi(strings.Trim(string(data), `"`))
	if err != nil {
		return fmt.Errorf("literature: %s is not a count", data)
	}
	*n = number(value)
	return nil
}

type preprintEntry struct {
	DOI      string `json:"doi"`
	Title    string `json:"title"`
	Abstract string `json:"abstract"`
	Version  string `json:"version"`
	License  string `json:"license"`
	Category string `json:"category"`
	JATS     string `json:"jatsxml"`
	Authors  string `json:"authors"`
	Date     string `json:"date"`
}

// preprint reads one details entry, and says whether q keeps it: in its
// category, where it names one, and naming a keyword, where it lists any.
func preprint(raw json.RawMessage, category string, keywords []string) (Paper, bool, error) {
	var entry preprintEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		return Paper{}, false, fmt.Errorf("literature: decode a bioRxiv entry: %w", err)
	}
	if entry.DOI == "" {
		return Paper{}, false, fmt.Errorf("literature: a bioRxiv entry without a DOI")
	}
	if category != "" && subject(entry.Category) != category {
		return Paper{}, false, nil
	}
	if !mentions(entry.Title+"\n"+entry.Abstract, keywords) {
		return Paper{}, false, nil
	}
	version, _ := strconv.Atoi(entry.Version)
	return Paper{
		DOI:       NormalizeDOI(entry.DOI),
		Title:     strings.TrimSpace(entry.Title),
		Abstract:  plainText(entry.Abstract),
		Kind:      KindBioRxiv,
		MediaType: "application/json",
		Record:    raw,
		License:   entry.License,
		jats:      entry.JATS,
		ver:       version,
	}, true, nil
}

// subject is a category as both bioRxiv's records and its query spell it.
func subject(raw string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(raw)), "_", " ")
}

// Reference is what a held record says of its paper beyond its title and
// abstract, each field the record's own claim and empty where it states none:
// a preprint names no journal, and a date is as precise as the record is.
type Reference struct {
	// Server is the service the record is from, as it spells its name.
	Server  string
	Authors []string
	Journal string
	// Published is the record's publication date, ISO at the precision it
	// states, or PubMed's MedlineDate as written where that is all it has.
	Published string
}

// Cite is the Reference a held record of kind carries, read from the record
// as captured; any other kind carries none.
func Cite(kind string, record []byte) (Reference, error) {
	switch kind {
	case KindPubMed:
		var article pubmedArticle
		if err := xml.Unmarshal(record, &article); err != nil {
			return Reference{}, fmt.Errorf("literature: decode a PubmedArticle: %w", err)
		}
		ref := Reference{Server: "PubMed", Journal: strings.TrimSpace(article.Journal), Published: article.published()}
		for _, author := range article.Authors {
			name := strings.TrimSpace(author.LastName + " " + author.Initials)
			if name == "" {
				name = strings.TrimSpace(author.CollectiveName)
			}
			if name != "" {
				ref.Authors = append(ref.Authors, name)
			}
		}
		return ref, nil
	case KindBioRxiv:
		var entry preprintEntry
		if err := json.Unmarshal(record, &entry); err != nil {
			return Reference{}, fmt.Errorf("literature: decode a bioRxiv entry: %w", err)
		}
		ref := Reference{Server: "bioRxiv", Published: strings.TrimSpace(entry.Date)}
		for _, author := range strings.Split(entry.Authors, ";") {
			if author = strings.TrimSpace(author); author != "" {
				ref.Authors = append(ref.Authors, author)
			}
		}
		return ref, nil
	}
	return Reference{}, nil
}

// published is the journal issue's date, ISO to the year, month or day it
// states. PubMed spells a month "Oct" or "10"; one it spells otherwise, or a
// MedlineDate's range, is kept as PubMed wrote it rather than read into a day.
func (a pubmedArticle) published() string {
	date := a.PubDate
	if date.Year == "" {
		return strings.TrimSpace(date.MedlineDate)
	}
	if date.Month == "" {
		return date.Year
	}
	month, err := strconv.Atoi(date.Month)
	if err != nil {
		named, err := time.Parse("Jan", date.Month)
		if err != nil {
			return strings.TrimSpace(date.Year + " " + date.Month + " " + date.Day)
		}
		month = int(named.Month())
	}
	published := fmt.Sprintf("%s-%02d", date.Year, month)
	if day, err := strconv.Atoi(date.Day); err == nil {
		published += fmt.Sprintf("-%02d", day)
	}
	return published
}
