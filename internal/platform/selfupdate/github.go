package selfupdate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// ErrNoReleaseFile says the latest release carries no file of that name.
var ErrNoReleaseFile = errors.New("selfupdate: the latest release carries no such file")

// GitHubRelease reads a file of a repository's latest release with a token, so
// that a worker holding one can serve a release of a private repository to a
// client holding none. It vouches for nothing: Release's signature check is
// what makes the bytes trustworthy, wherever they were read from.
//
// Each Open asks which release is latest, so a release published between the
// manifest and the asset is a digest mismatch Release refuses, not a mix.
type GitHubRelease struct {
	// Repository is owner/name.
	Repository string
	Token      string
	Client     *http.Client
	// API is GitHub's REST API, or a test's.
	API string
}

// Open answers the named file's bytes, its length and the tag of the release
// it is from. The asset request is redirected to storage that refuses a
// token; net/http drops the Authorization header on a redirect to another host.
func (g GitHubRelease) Open(ctx context.Context, name string) (io.ReadCloser, int64, string, error) {
	if g.Token == "" {
		return nil, 0, "", errors.New("selfupdate: no GitHub token to read the release with")
	}
	resp, err := g.get(ctx, strings.TrimSuffix(g.API, "/")+"/repos/"+g.Repository+"/releases/latest", "application/vnd.github+json")
	if err != nil {
		return nil, 0, "", err
	}
	var latest struct {
		Tag    string `json:"tag_name"`
		Assets []struct {
			Name string `json:"name"`
			URL  string `json:"url"`
		} `json:"assets"`
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, maxManifest<<4)).Decode(&latest)
	_ = resp.Body.Close()
	if err != nil {
		return nil, 0, "", fmt.Errorf("selfupdate: read the latest release: %w", err)
	}
	for _, asset := range latest.Assets {
		if asset.Name != name {
			continue
		}
		resp, err := g.get(ctx, asset.URL, "application/octet-stream")
		if err != nil {
			return nil, 0, "", err
		}
		return resp.Body, resp.ContentLength, latest.Tag, nil
	}
	return nil, 0, "", fmt.Errorf("%w: %s", ErrNoReleaseFile, name)
}

func (g GitHubRelease) get(ctx context.Context, url, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("Authorization", "Bearer "+g.Token)
	resp, err := g.Client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("selfupdate: GitHub answered %s", resp.Status)
	}
	return resp, nil
}
