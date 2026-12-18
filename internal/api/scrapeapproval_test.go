package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/defs"
	"github.com/Yata-Dash/Yata-Dash/internal/fetch"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/scrape"
)

// add posts one tracker through the real create handler and returns the view
// it answers with.
func add(t *testing.T, d *Deps, body string) models.TrackerView {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/api/trackers", strings.NewReader(body))
	w := httptest.NewRecorder()
	createTracker(d)(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("create tracker -> %d: %s", w.Code, w.Body.String())
	}
	var v models.TrackerView
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	return v
}

// approvedSite points d at a registry where the made-up site at url has a
// def recording its staff's approval, so the scrape path can run against it.
func approvedSite(t *testing.T, d *Deps, url string) {
	t.Helper()
	onlyDef(t, d, fmt.Sprintf(`{"schema_version":1,"key":"agreed","name":"Agreed","url":%q,"type":"unit3d",
		"approved_by":{"name":"alice","date":"2026-01-01"}}`, url))
}

// approvalDeps has two made-up defs on the stock UNIT3D type: one whose staff
// approved scraping and one nobody has asked.
func approvalDeps(t *testing.T) *Deps {
	t.Helper()
	d := testDeps(t)
	dir := t.TempDir()
	unit3d, err := os.ReadFile("../../defs/types/unit3d.json")
	if err != nil {
		t.Fatal(err)
	}
	manual, err := os.ReadFile("../../defs/types/manual.json")
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"types/unit3d.json":     string(unit3d),
		"types/manual.json":     string(manual),
		"trackers/agreed.json":  `{"schema_version":1,"key":"agreed","name":"Agreed","url":"https://agreed.example","type":"unit3d","approved_by":{"name":"alice","date":"2026-01-01"}}`,
		"trackers/unasked.json": `{"schema_version":1,"key":"unasked","name":"Unasked","url":"https://unasked.example","type":"unit3d"}`,
	} {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if d.Reg, err = defs.Load(dir); err != nil {
		t.Fatal(err)
	}
	d.Fetch = fetch.NewClient(d.Reg, "")
	return d
}

// Scraping needs the tracker's approval, recorded in its def. A tracker added
// by hand on a type that can scrape, or one whose def nobody has approved,
// is API only — and the user asking for scraping doesn't change that.
func TestScrapingNeedsTheTrackersApproval(t *testing.T) {
	cases := []struct {
		name        string
		body        string
		scrape      bool // supports_html_scrape
		notApproved bool // scrape_not_approved
	}{
		{"no def, type chosen by hand", `{"url":"https://nobody-has-a-def.example","type":"unit3d"}`, false, true},
		{"no def, the user asks to scrape", `{"url":"https://nobody-has-a-def.example","type":"unit3d","api_only":false}`, false, true},
		{"def nobody approved, the user asks to scrape", `{"url":"https://unasked.example","api_only":false}`, false, true},
		{"approved def", `{"url":"https://agreed.example"}`, true, false},
		{"manual entry: never scraped, so approval isn't the reason", `{"url":"https://typed-in.example","type":"manual"}`, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := approvalDeps(t)
			v := add(t, d, c.body)
			if v.SupportsHTMLScrape != c.scrape || v.ScrapeNotApproved != c.notApproved {
				t.Errorf("supports_html_scrape=%v scrape_not_approved=%v, want %v %v",
					v.SupportsHTMLScrape, v.ScrapeNotApproved, c.scrape, c.notApproved)
			}
			if v.ScrapeDisabledByTracker && c.notApproved {
				t.Error("no approval isn't the tracker refusing")
			}
			if v.APIOnly {
				t.Error("api_only is the user's own setting; the lock must not write it")
			}
		})
	}
}

// With a username and cookie set and the user's API-only switch off, the
// policy still refuses an unapproved tracker, and says why.
func TestScrapePolicySaysNotApproved(t *testing.T) {
	d := approvalDeps(t)
	now := time.Now()
	for _, c := range []struct {
		url, want string
	}{
		{"https://nobody-has-a-def.example", "not_approved"},
		{"https://unasked.example", "not_approved"},
		{"https://agreed.example", ""},
	} {
		tr := models.Tracker{ID: "t1", URL: c.url, Type: "unit3d", Username: "alice", SessionCookie: "s=1", Enabled: true}
		p := scrape.Evaluate(d.Cfg.Settings(), tr, d.Reg.ResolveScrape(tr.URL, tr.Type), d.DB, now)
		if p.Reason != c.want || p.Allowed != (c.want == "") {
			t.Errorf("%s: allowed=%v reason=%q, want reason %q", c.url, p.Allowed, p.Reason, c.want)
		}
	}
}
