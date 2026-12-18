package main

import (
	"net/http"

	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// mountDiscovery serves the corpus's filter-field discovery on every shape of
// serve, on the mux every other route shares, so it sits behind the same
// Identified wherever readers are known and answers the public scope where
// nobody is, exactly as the page does. The board's fields, status and agent,
// are not here: their surfaces call internal/query/app in-process, and the
// worker serves no discovery route.
func mountDiscovery(mux *http.ServeMux, answers *corpusapp.Answers) {
	mux.HandleFunc("GET "+corpusapp.DiscoveryPath, answers.Discovery())
}
