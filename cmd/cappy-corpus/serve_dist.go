package main

import (
	"errors"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/morris-frank/cappy/internal/platform/objectstore"
)

const (
	// envDistBucket is the private bucket the release workflow copies cappy's
	// linux asset and its signed manifest into, under cappy/<tag>/ and
	// cappy/latest/ (the deployment's Terraform core/corpus). Unset, serve offers
	// no /dist.
	envDistBucket = "CAPPY_DIST_BUCKET"
	// distPath is where serve answers it: GET /dist/cappy/<tag>/<asset>.
	distPath = "/dist/cappy/"
)

var (
	distVersion = regexp.MustCompile(`^(latest|v[0-9]+\.[0-9]+\.[0-9]+)$`)
	// distAssets are what the release copies there: never a darwin asset,
	// which a desk installs from the release itself.
	distAssets = []string{"cappy-linux-amd64", "SHA256SUMS", "SHA256SUMS.minisig"}
)

// mountDist is the release mirror, a sixth kind of request on serve's
// listener because its argument is the vault remote's: a shared worker has
// no GitHub seat, so it installs a pinned cappy from here, past the same
// assertion, as any verified reader may. Behind IAP alone.
func mountDist(mux *http.ServeMux) {
	bucket := strings.TrimSpace(os.Getenv(envDistBucket))
	if bucket == "" {
		return
	}
	mux.Handle("GET "+distPath+"{version}/{asset}", distHandler(prefixedBucketStore(bucket, "").(objectstore.Opener)))
}

func distHandler(bucket objectstore.Opener) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		version, asset := r.PathValue("version"), r.PathValue("asset")
		if !distVersion.MatchString(version) || !slices.Contains(distAssets, asset) {
			http.NotFound(w, r)
			return
		}
		blob, err := bucket.Open(r.Context(), "cappy/"+version+"/"+asset)
		if errors.Is(err, objectstore.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			slog.ErrorContext(r.Context(), "dist: the release mirror did not answer", "version", version, "asset", asset, "err", err)
			http.Error(w, "the release mirror did not answer", http.StatusBadGateway)
			return
		}
		defer func() { _ = blob.Close() }()
		w.Header().Set("Content-Type", "application/octet-stream")
		if version == "latest" {
			w.Header().Set("Cache-Control", "no-store")
		}
		http.ServeContent(w, r, asset, blob.Modified, blob)
	}
}
