package link

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/textproto"
	"net/url"
	"os"
	"strings"
	"testing"
)

// TestALoginRedirectIsARefusalAndNotContent fails with error = nil and the
// sign-in form as the body when checkRedirect's login test is removed.
func TestALoginRedirectIsARefusalAndNotContent(t *testing.T) {
	for name, location := range map[string]string{
		"a sign-in path":        "/login?next=%2Fpaper",
		"Google's ServiceLogin": "/ServiceLogin",
		"a return address":      "/gate?continue=http://HOST/paper",
	} {
		t.Run(name, func(t *testing.T) {
			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/paper" {
					loc := location
					if loc == "/gate?continue=http://HOST/paper" {
						loc = "/gate?continue=" + srv.URL + "/paper"
					}
					http.Redirect(w, r, loc, http.StatusFound)
					return
				}
				_, _ = io.WriteString(w, "<form>sign in</form>")
			}))
			defer srv.Close()

			got, err := New(WithHTTPClient(srv.Client())).Fetch(context.Background(), srv.URL+"/paper")
			if !errors.Is(err, ErrLoginRedirect) {
				if got.Body != nil {
					body, _ := io.ReadAll(got.Body)
					t.Fatalf("Fetch() err = %v, body %q; want ErrLoginRedirect", err, body)
				}
				t.Fatalf("Fetch() err = %v, want ErrLoginRedirect", err)
			}
		})
	}
}

func TestAnOrdinaryRedirectIsFollowedAndTheFinalURLKept(t *testing.T) {
	var sawReferer string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/old" {
			http.Redirect(w, r, "/new/", http.StatusMovedPermanently)
			return
		}
		sawReferer = r.Header.Get("Referer")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<p>page</p>")
	}))
	defer srv.Close()

	got, err := New(WithHTTPClient(srv.Client())).Fetch(context.Background(), srv.URL+"/old")
	if err != nil {
		t.Fatalf("Fetch() = %v", err)
	}
	defer func() { _ = got.Body.Close() }()
	body, _ := io.ReadAll(got.Body)
	if got.Final != srv.URL+"/new/" || got.MediaType != "text/html" || string(body) != "<p>page</p>" || got.FetchedAt.IsZero() {
		t.Errorf("Fetch() = %+v, body %q", got, body)
	}
	if sawReferer != "" {
		t.Errorf("Referer = %q, want none sent", sawReferer)
	}
}

func TestANon2xxIsARefusal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "sign in", http.StatusUnauthorized)
	}))
	defer srv.Close()
	if _, err := New(WithHTTPClient(srv.Client())).Fetch(context.Background(), srv.URL); !errors.Is(err, ErrRefused) {
		t.Errorf("Fetch() = %v, want ErrRefused", err)
	}
}

// The default client dials public addresses only, so a loopback server is
// never reached however the URL spells it.
func TestOnlyAPublicAddressIsDialled(t *testing.T) {
	reached := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	defer srv.Close()

	if _, err := New().Fetch(context.Background(), srv.URL); !errors.Is(err, ErrNotPublic) {
		t.Errorf("Fetch(%s) = %v, want ErrNotPublic", srv.URL, err)
	}
	if reached {
		t.Error("the loopback server was reached")
	}
}

func TestAURLThatIsNotPublicHTTPIsRefusedBeforeAnythingIsSent(t *testing.T) {
	for _, raw := range []string{"file:///etc/passwd", "ftp://example.com/x", "https://user:pw@example.com/", "http:///nohost"} {
		if _, err := New().Fetch(context.Background(), raw); !errors.Is(err, ErrNotPublic) {
			t.Errorf("Fetch(%q) = %v, want ErrNotPublic", raw, err)
		}
	}
}

func TestPublicIsGlobalUnicastOutsideEveryPrivateRange(t *testing.T) {
	for addr, want := range map[string]bool{
		"93.184.215.14": true, "2606:4700::1111": true,
		"127.0.0.1": false, "10.1.2.3": false, "192.168.1.1": false, "172.16.0.1": false,
		"169.254.169.254": false, "100.64.0.1": false, "0.0.0.0": false, "::1": false,
		"fd00::1": false, "fe80::1": false, "::ffff:127.0.0.1": false, "224.0.0.1": false,
	} {
		if got := Public(netip.MustParseAddr(addr)); got != want {
			t.Errorf("Public(%s) = %v, want %v", addr, got, want)
		}
	}
}

func TestTheClientDoesNotHoldTheDefaultClient(t *testing.T) {
	if New().httpClient == http.DefaultClient {
		t.Fatal("the link client holds http.DefaultClient")
	}
}

// TestAGoogleNewsFeedLinkIsRefusedAtGooglesConsentPage replays the first
// response news.google.com gave on 2026-10-16 for an RSS search's entry link
// (testdata/link/google-news-article-302.txt, set-cookie lines removed): a 302
// to consent.google.com carrying the article link back as continue=, which is
// a sign-in by the return-address rule, so the feed's link is never content.
func TestAGoogleNewsFeedLinkIsRefusedAtGooglesConsentPage(t *testing.T) {
	raw, err := os.ReadFile("../../../../testdata/link/google-news-article-302.txt")
	if err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(bytes.NewReader(raw))
	if _, err := r.ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	header, err := textproto.NewReader(r).ReadMIMEHeader()
	if err != nil && !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	location := header.Get("Location")
	if !strings.HasPrefix(location, "https://consent.google.com/") {
		t.Fatalf("fixture Location = %q, want Google's consent page", location)
	}

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/rss/articles/") {
			loc := strings.NewReplacer("https://consent.google.com", srv.URL, "https://news.google.com", srv.URL).Replace(location)
			http.Redirect(w, r, loc, http.StatusFound)
			return
		}
		_, _ = io.WriteString(w, "<form>consent</form>")
	}))
	defer srv.Close()

	continued, _ := url.Parse(location)
	article, _ := url.Parse(continued.Query().Get("continue"))
	if _, err := New(WithHTTPClient(srv.Client())).Fetch(context.Background(), srv.URL+article.RequestURI()); !errors.Is(err, ErrLoginRedirect) {
		t.Fatalf("Fetch() = %v, want ErrLoginRedirect", err)
	}
}
