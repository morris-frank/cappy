package favicon_test

import (
	"bytes"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/favicon"
	"github.com/morris-frank/cappy/internal/platform/objectstore/objectstoretest"
)

// png is a 1×1 PNG, the smallest raster http.DetectContentType names.
var png, _ = base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==")

var now = time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)

func site(t *testing.T, routes map[string]func(http.ResponseWriter)) (*favicon.Client, string) {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if route, ok := routes[r.URL.Path]; ok {
			route(w)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return favicon.New(favicon.WithHTTPClient(srv.Client())), strings.TrimPrefix(srv.URL, "https://")
}

func TestReadTakesTheIconTheFrontPageNames(t *testing.T) {
	client, host := site(t, map[string]func(http.ResponseWriter){
		"/": func(w http.ResponseWriter) {
			_, _ = w.Write([]byte(`<html><head><link rel="stylesheet" href="/s.css"><link href='/static/fav.png' REL="shortcut icon"></head></html>`))
		},
		"/static/fav.png": func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "text/plain") // the bytes decide, not the header
			_, _ = w.Write(png)
		},
	})
	icon := client.Read(t.Context(), host, now)
	if !icon.Held() || icon.MediaType != "image/png" || !strings.HasSuffix(icon.From, "/static/fav.png") || !icon.ReadAt.Equal(now) {
		t.Fatalf("Read() = %+v, want the linked PNG", icon)
	}
}

// An SVG, an oversized image and a page with no link all fall through to
// /favicon.ico; a site with none is checked and holds nothing.
func TestReadRefusesWhatIsNotASmallRasterImage(t *testing.T) {
	client, host := site(t, map[string]func(http.ResponseWriter){
		"/": func(w http.ResponseWriter) {
			_, _ = w.Write([]byte(`<link rel="icon" href="/i.svg"><link rel="icon" href="/big.png">`))
		},
		"/i.svg": func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "image/svg+xml")
			_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))
		},
		"/big.png": func(w http.ResponseWriter) {
			_, _ = w.Write(append(slices.Clone(png), make([]byte, favicon.MaxBytes)...))
		},
	})
	icon := client.Read(t.Context(), host, now)
	if icon.Held() || icon.Failed == "" || !icon.CheckedAt.Equal(now) {
		t.Fatalf("Read() = %+v, want nothing held and why", icon)
	}
	if !icon.Due(now.Add(25*time.Hour)) || icon.Due(now.Add(time.Hour)) {
		t.Error("a site that answered none is asked again after a day")
	}

	client, host = site(t, map[string]func(http.ResponseWriter){
		"/favicon.ico": func(w http.ResponseWriter) { _, _ = w.Write(append([]byte{0, 0, 1, 0}, make([]byte, 64)...)) },
	})
	icon = client.Read(t.Context(), host, now)
	if icon.MediaType != "image/x-icon" || icon.Due(now.Add(29*24*time.Hour)) || !icon.Due(now.Add(favicon.Refresh)) {
		t.Fatalf("Read() = %+v, want /favicon.ico, kept thirty days", icon)
	}
}

func TestHostIsThePublicSiteAURLNames(t *testing.T) {
	for raw, want := range map[string]string{
		"https://www.AgFunderNews.com/x": "agfundernews.com",
		"http://bioengineer.org":         "bioengineer.org",
		"https://169.254.169.254/":       "",
		"http://metadata/":               "",
		"ftp://example.org/":             "",
		"":                               "",
	} {
		if got := favicon.Host(raw); got != want {
			t.Errorf("Host(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestTheStoreKeepsIconsAndMergesTheIndex(t *testing.T) {
	data := objectstoretest.NewMemory()
	w := favicon.NewWriter(data)
	icon := favicon.Icon{Host: "agfundernews.com", CheckedAt: now, ReadAt: now, MediaType: "image/png", Data: png}
	if err := w.PutIcon(t.Context(), icon); err != nil {
		t.Fatal(err)
	}
	if err := w.PutIcon(t.Context(), icon); err != nil {
		t.Fatalf("PutIcon() again = %v, want it replaced", err)
	}
	got, found, err := favicon.NewStore(data).Icon(t.Context(), "agfundernews.com")
	if err != nil || !found || !bytes.Equal(got.Data, png) {
		t.Fatalf("Icon() = %+v, %v, %v", got, found, err)
	}

	if err := w.Merge(t.Context(), map[string]string{"feeds/watch-a/1": "agfundernews.com"}, map[string]string{"watch-a": "Watch A"}, map[string]string{"watch-a": "news.google.com"}, map[string]bool{"agfundernews.com": true, "gone.org": false}); err != nil {
		t.Fatal(err)
	}
	if err := w.Merge(t.Context(), map[string]string{"feeds/watch-a/2": "seedworld.com"}, map[string]string{"seed-world": "Seed World"}, map[string]string{"seed-world": "seedworld.com"}, map[string]bool{"seedworld.com": true}); err != nil {
		t.Fatal(err)
	}
	index, err := w.Index(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(index.Publishers) != 2 || len(index.Titles) != 2 || len(index.Sites) != 2 || !slices.Equal(index.Held, []string{"agfundernews.com", "seedworld.com"}) {
		t.Errorf("Index() = %+v, want both merges kept", index)
	}
}
