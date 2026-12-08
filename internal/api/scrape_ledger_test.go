package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

// profileServer answers a UNIT3D API and counts requests for anything else,
// which is the profile page a scrape would fetch.
func profileServer(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var profileHits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			fmt.Fprint(w, `{"username":"alice","group":"User","uploaded":400,"downloaded":100,"ratio":4}`)
			return
		}
		profileHits.Add(1)
		fmt.Fprint(w, `<html><body>Uploaded 1 TiB</body></html>`)
	}))
	t.Cleanup(ts.Close)
	return ts, &profileHits
}

// The Add form's Test never requests the profile page of a tracker that
// isn't saved: it has no scrape log, so every click would reach the tracker
// outside the cooldown and the daily cap.
func TestUnsavedTrackerTestNeverScrapes(t *testing.T) {
	ts, profileHits := profileServer(t)
	d := testDeps(t)
	laddered(t, d, ts.URL)
	router := NewRouter(d)
	body := fmt.Sprintf(`{"url":%q,"api_key":"k","username":"alice","session_cookie":"session=abc"}`, ts.URL)
	for range 3 {
		rec := postJSON(t, router, "/api/trackers/test-adhoc", body)
		if rec.Code != http.StatusOK {
			t.Fatalf("adhoc test: %d %s", rec.Code, rec.Body.String())
		}
		var res TrackerTestResult
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		if res.Scrape.Status != "untested" || res.Scrape.Detail != "save_to_test" {
			t.Errorf("scrape check = %+v, want untested/save_to_test", res.Scrape)
		}
	}
	if n := profileHits.Load(); n != 0 {
		t.Errorf("unsaved Tests requested the profile page %d times, want 0", n)
	}
}

// A saved tracker's Test refuses to scrape when the scrape log can't be read.
func TestTrackerTestRefusesToScrapeWithoutTheLedger(t *testing.T) {
	ts, profileHits := profileServer(t)
	d := testDeps(t)
	laddered(t, d, ts.URL)
	tr := models.Tracker{ID: "ledger", Name: "Ladder", URL: ts.URL, Type: "unit3d", APIKey: "k",
		Username: "alice", SessionCookie: "session=abc", Enabled: true}
	if err := d.Cfg.AddTracker(tr); err != nil {
		t.Fatal(err)
	}
	d.DB.Close() // every read of the scrape log now fails

	res := runTrackerTest(d, tr)
	if res.Scrape.Status != "blocked" || res.Scrape.Detail != "ledger_error" {
		t.Errorf("scrape check = %+v, want blocked/ledger_error", res.Scrape)
	}
	if n := profileHits.Load(); n != 0 {
		t.Errorf("profile page requested %d times without a readable scrape log", n)
	}
}
