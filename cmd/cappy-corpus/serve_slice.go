package main

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	"github.com/morris-frank/cappy/internal/platform/iap"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// slicePath is where [serve] slice_reader, the worker VM's account, fetches
// one owner's slice of identity-scoped custody: `?owner=` lists it, and
// `&key=` reads one object it lists. The owner is answered exactly as
// though IAP had verified them — MayRead and the own-sessions rule — so
// custody stays cappy-corpus's and the worker holds no corpus credential.
// Not a catalogue row, for uploadPath's reason, and mounted only behind IAP.
// Rejected: the worker reading the bucket itself, a second place deciding
// what an owner may read. Slack and hubspot per person are absent on
// purpose: their per-person rule is not decided, and a public source is
// nobody's slice.
const slicePath = "/slice"

// slice answers slicePath: 403 in words to any caller but account, 400 for
// no owner, and otherwise the owner's slice, or one object of it, 404 for a
// key outside it exactly as for one nothing holds.
func (p teamCorpus) slice(account string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		caller, _ := corpusapp.ReaderFrom(r.Context())
		query := r.URL.Query()
		owner := strings.ToLower(strings.TrimSpace(query.Get("owner")))
		switch {
		case account == "" || caller != account:
			http.Error(w, "only [serve] slice_reader names an owner; every other caller reads as themselves", http.StatusForbidden)
			return
		case owner == "":
			http.Error(w, "name the owner whose slice to fetch", http.StatusBadRequest)
			return
		}
		ctx := corpusapp.WithReader(r.Context(), owner)
		held, err := p.ownerSlice(ctx)
		if err != nil {
			http.Error(w, "custody was not read", http.StatusInternalServerError)
			return
		}
		key := query.Get("key")
		if key == "" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(held)
			return
		}
		capture := strings.TrimSuffix(strings.TrimSuffix(key, artifactstore.SidecarKey("")), artifactstore.AgentSessionKey(""))
		listed := slices.ContainsFunc(held.Documents, func(d corpusapp.HeldDocument) bool { return d.Hash == key }) ||
			slices.ContainsFunc(held.Captures, func(c corpusapp.HeldCapture) bool { return c.Key == capture })
		if !listed {
			http.Error(w, key+" is not in this owner's slice", http.StatusNotFound)
			return
		}
		object, found, err := p.Object(ctx, key)
		switch {
		case err != nil:
			http.Error(w, "custody was not read", http.StatusInternalServerError)
		case !found:
			http.Error(w, key+" is not in this owner's slice", http.StatusNotFound)
		default:
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(object)
		}
	}
}

// ownerSlice is Holdings narrowed to the context reader's meetings, with the
// captures they cite.
func (p teamCorpus) ownerSlice(ctx context.Context) (corpusapp.Holdings, error) {
	held, err := p.Holdings(ctx)
	if err != nil {
		return corpusapp.Holdings{}, err
	}
	slice := corpusapp.Holdings{Documents: held.Documents}
	for _, capture := range held.Captures {
		cited := slices.ContainsFunc(held.Documents, func(d corpusapp.HeldDocument) bool { return slices.Contains(d.Parts, capture.ContentHash) })
		if cited {
			slice.Captures = append(slice.Captures, capture)
		}
	}
	return slice, nil
}

// sliceReaderIdentifier is next, admitting beside it the one service account
// [serve] slice_reader names, on slicePath alone.
type sliceReaderIdentifier struct {
	next     corpusapp.Identifier
	verifier *iap.Verifier
	account  string
}

func (s sliceReaderIdentifier) Identify(r *http.Request) (string, error) {
	reader, err := s.next.Identify(r)
	if err == nil || r.URL.Path != slicePath {
		return reader, err
	}
	return s.verifier.IdentifyAccount(r, s.account)
}
