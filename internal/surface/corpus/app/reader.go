package app

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
)

// ScopeReadable is the scope a search answers once the listener knows who is
// asking: the public sources, and every meeting and conversation whose
// roster carries the reader's address.
const ScopeReadable = "readable"

// Identifier says who sent a request, from a credential a gateway in front
// of the listener attached and this process verified. An error is a request
// nobody verified, whatever the reason; the reason is for the log.
type Identifier interface {
	Identify(r *http.Request) (string, error)
}

type readerKey struct{}

// ReaderFrom answers the verified address a request was sent by, and false
// where the listener runs without an Identifier — the loopback, public-only
// case, where nobody is known and nothing but the public scope is read.
func ReaderFrom(ctx context.Context) (string, bool) {
	reader, ok := ctx.Value(readerKey{}).(string)
	return reader, ok && reader != ""
}

// WithReader is the context a verified request is answered under. Only
// Identified and tests call it: a reader is never read from anything the
// request itself carries in its query or body.
func WithReader(ctx context.Context, reader string) context.Context {
	return context.WithValue(ctx, readerKey{}, reader)
}

type corpusAdminKey struct{}

// CorpusAdminFrom is whether the listener marked the request's reader as
// holding the corpus-admin grant, who reads every meeting; false unless
// marked. It changes only where /meetings opens (ownMeetings), never what
// the reader may read.
func CorpusAdminFrom(ctx context.Context) bool {
	admin, _ := ctx.Value(corpusAdminKey{}).(bool)
	return admin
}

// WithCorpusAdmin marks ctx's reader a corpus admin. Only the composition
// root, which holds the roster, and tests call it, after WithReader.
func WithCorpusAdmin(ctx context.Context) context.Context {
	return context.WithValue(ctx, corpusAdminKey{}, true)
}

// Identified answers every request only once identifier verified who sent
// it, and 401 otherwise, before any route runs. The refusal names no reason:
// which check failed is for the log.
func Identified(next http.Handler, identifier Identifier, logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reader, err := identifier.Identify(r)
		if err == nil && reader == "" {
			err = errors.New("the credential verified and named nobody")
		}
		if err != nil {
			logger.WarnContext(r.Context(), "corpus surface: an unverified request", "err", err)
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unverified"})
			return
		}
		next.ServeHTTP(w, r.WithContext(WithReader(r.Context(), reader)))
	})
}
