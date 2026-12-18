// Package app is the filter grammar's application API: what a surface calls
// to read a search box's line, Parse, and to offer its field values, Index.
// It is how the grammar reaches a surface, rather than the kernel, because
// the grammar is a rule and not a shared value: a surface hands it strings
// and gets strings back.
package app

import (
	"maps"
	"slices"
)

// Index is the discovery index: the distinct values each of a set of fields
// takes over some records, for a search box to suggest. It holds only what
// it was handed, so what it reveals is decided by whoever chose the records:
// a surface builds one per request from what that reader may read, and never
// keeps one between readers.
type Index struct {
	values map[string][]string
}

// NewIndex indexes records, each a field name mapped to its values,
// over fields alone. A field in fields that no record names a value of is
// known and empty; one a record names and fields does not is ignored, so a
// surface decides which of its fields are offered. Empty values are dropped:
// they name nothing to filter on.
func NewIndex(fields []string, records []map[string][]string) Index {
	values := make(map[string][]string, len(fields))
	for _, field := range fields {
		var seen []string
		for _, record := range records {
			for _, v := range record[field] {
				if v != "" {
					seen = append(seen, v)
				}
			}
		}
		slices.Sort(seen)
		values[field] = slices.Clip(slices.Compact(seen))
	}
	return Index{values: values}
}

// Fields are the fields the index was built over, sorted.
func (i Index) Fields() []string {
	return slices.Sorted(maps.Keys(i.values))
}

// Values are field's distinct values, sorted bytewise — so values differing
// only in case are both listed, as a filter would meet both — and false for a
// field the index was not built over.
func (i Index) Values(field string) ([]string, bool) {
	values, known := i.values[field]
	return values, known
}

// Suggest is field's values a partial value matches under the grammar's own
// Fuzzy, in Values' order, so a suggestion is exactly a value
// field:partial would keep; false for a field the index was not built over.
func (i Index) Suggest(field, partial string) ([]string, bool) {
	values, known := i.values[field]
	if !known {
		return nil, false
	}
	var matched []string
	for _, v := range values {
		if Fuzzy(partial, v) {
			matched = append(matched, v)
		}
	}
	return matched, true
}
