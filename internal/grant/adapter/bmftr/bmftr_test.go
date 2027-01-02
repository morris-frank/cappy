package bmftr_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/grant/adapter/bmftr"
	"github.com/morris-frank/cappy/internal/platform/httpx"
)

func row(kind, href, title, topics, issued, deadline string) string {
	return fmt.Sprintf(`<tr>
  <td>
    %s
  </td>
  <td>
    <a href="%s">%s</a>
  </td>
  <td>
    %s
  </td>
  <td>
    %s
  </td>
  <td>
    %s
  </td>
</tr>`, kind, href, title, topics, issued, deadline)
}

func TestOpenWalksTheListingToTheFloorAndReadsEachLiveCall(t *testing.T) {
	var srvURL string
	var fetched []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetched = append(fetched, r.URL.Path+"?"+r.URL.RawQuery)
		switch {
		case strings.HasSuffix(r.URL.Path, "Bekanntmachungsuche_Formular.html"):
			var rows []string
			switch r.URL.Query().Get("gtp") {
			case "1051594_list%3D1":
				rows = []string{
					row("Förderbekanntmachung", srvURL+"/a.html", "Richtlinie „Invented Böden“", "Forschung | Umwelt", "15.12.2026", "02.03.2027"),
					row("Änderungsbekanntmachung", srvURL+"/amend.html", "Änderung", "Forschung", "10.12.2026", ""),
					row("Förderbekanntmachung", srvURL+"/closed.html", "Closed", "Forschung", "01.11.2026", "01.12.2026"),
				}
			case "1051594_list%3D2":
				rows = []string{
					row("Förderbekanntmachung", srvURL+"/rolling.html", "Rolling", "Forschung", "01.06.2026", ""),
					row("Förderbekanntmachung", srvURL+"/old.html", "Old", "Forschung", "01.01.2025", ""),
				}
			case "1051594_list%3D3":
				t.Error("walked past the floor")
			}
			_, _ = fmt.Fprintf(w, "<html><table><tbody>%s</tbody></table></html>", strings.Join(rows, "\n"))
		default:
			_, _ = fmt.Fprintf(w, "<html><nav>menu</nav><main><h1>%s</h1><p>Bodenmikrobiom &amp; Fernerkundung.</p></main></html>", r.URL.Path)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL
	d := func(s string) time.Time { tm, _ := time.Parse("2006-01-02", s); return tm }
	calls, err := bmftr.New(httpx.New(), srv.URL, d("2026-01-01"), d("2027-01-02")).Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 {
		t.Fatalf("calls = %+v, want the live call and the rolling one", calls)
	}
	c := calls[0]
	if c.ID != "a" || c.Funder != "BMFTR" || c.Title != "Richtlinie „Invented Böden“" || c.Programme != "Forschung | Umwelt" || c.URL != srv.URL+"/a.html" {
		t.Errorf("call = %+v", c)
	}
	if c.Opens.Format("2006-01-02") != "2026-12-15" || c.Deadline.Format("2006-01-02") != "2027-03-02" {
		t.Errorf("dates = %v %v", c.Opens, c.Deadline)
	}
	if !strings.Contains(c.Topic, "Bodenmikrobiom & Fernerkundung.") || strings.Contains(c.Topic, "menu") {
		t.Errorf("topic = %q, want the page's main text alone", c.Topic)
	}
	if !calls[1].Deadline.IsZero() {
		t.Errorf("rolling deadline = %v, want unknown", calls[1].Deadline)
	}
	for _, f := range fetched {
		if strings.Contains(f, "closed") || strings.Contains(f, "amend") {
			t.Errorf("fetched %s, which is past its deadline or an amendment", f)
		}
	}
}
