package main

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/platform/httpx"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
)

const (
	// envDistBucket is a private bucket holding cappy's linux asset and its
	// signed manifest under cappy/<tag>/ and cappy/latest/ (the deployment's
	// Terraform core/corpus). With neither it nor envDistRepository set, serve
	// offers no /dist.
	envDistBucket = "CAPPY_DIST_BUCKET"
	// envDistRepository is a public GitHub repository whose releases serve
	// proxies in the bucket's place, so no workflow has to push a mirror.
	// It wins over the bucket where both are set.
	envDistRepository = "CAPPY_DIST_REPOSITORY"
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
	if repo := strings.TrimSpace(os.Getenv(envDistRepository)); repo != "" {
		mux.Handle("GET "+distPath+"{version}/{asset}", releaseDist("https://github.com/"+repo, httpx.New(httpx.WithTimeout(5*time.Minute))))
		return
	}
	bucket := strings.TrimSpace(os.Getenv(envDistBucket))
	if bucket == "" {
		return
	}
	mux.Handle("GET "+distPath+"{version}/{asset}", distHandler(prefixedBucketStore(bucket, "").(objectstore.Opener)))
}

// releaseDist proxies a release asset rather than redirecting to it: the
// hosts' installer curls without -L.
func releaseDist(repo string, client *http.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		version, asset := r.PathValue("version"), r.PathValue("asset")
		if !distVersion.MatchString(version) || !slices.Contains(distAssets, asset) {
			http.NotFound(w, r)
			return
		}
		src := repo + "/releases/download/" + version + "/" + asset
		if version == "latest" {
			src = repo + "/releases/latest/download/" + asset
		}
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, src, nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		resp, err := client.Do(req)
		if err != nil {
			slog.ErrorContext(r.Context(), "dist: the release did not answer", "version", version, "asset", asset, "err", err)
			http.Error(w, "the release did not answer", http.StatusBadGateway)
			return
		}
		defer func() { _ = resp.Body.Close() }()
		switch resp.StatusCode {
		case http.StatusOK:
		case http.StatusNotFound:
			http.NotFound(w, r)
			return
		default:
			http.Error(w, "the release answered "+resp.Status, http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		if version == "latest" {
			w.Header().Set("Cache-Control", "no-store")
		}
		_, _ = io.Copy(w, resp.Body)
	}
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
