package api

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/stats"
	"github.com/Yata-Dash/Yata-Dash/internal/store"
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

// scrapeLogBreaker gives d a database of its own and returns funcs that make
// every write of the scrape log fail, as a full disk would, and undo that.
func scrapeLogBreaker(t *testing.T, d *Deps) (breakWrites, repair func()) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "yata.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	d.DB, d.Stats = db, stats.New(db)
	exec := func(q string) {
		raw, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer raw.Close()
		if _, err := raw.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return func() {
			exec(`CREATE TRIGGER fail_scrape_log BEFORE INSERT ON scrape_log
				BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
		}, func() {
			exec(`DROP TRIGGER fail_scrape_log`)
		}
}

// A scrape the scrape log couldn't record holds back the next one: the
// tracker received a request the log doesn't show, so the cooldown can't be
// checked until the log takes it. Once it does, the cooldown counts it.
func TestUnrecordedScrapeHoldsBackTheNext(t *testing.T) {
	ts, profileHits := profileServer(t)
	d := testDeps(t)
	laddered(t, d, ts.URL)
	breakWrites, repair := scrapeLogBreaker(t, d)
	tr := models.Tracker{ID: "unrecorded", Name: "Ladder", URL: ts.URL, Type: "unit3d", APIKey: "k",
		Username: "alice", SessionCookie: "session=abc", Enabled: true}
	if err := d.Cfg.AddTracker(tr); err != nil {
		t.Fatal(err)
	}
	breakWrites()

	if res := runTrackerTest(d, tr); profileHits.Load() != 1 {
		t.Fatalf("first Test: scrape %+v after %d profile requests, want 1", res.Scrape, profileHits.Load())
	}
	res := runTrackerTest(d, tr)
	if res.Scrape.Status != "blocked" || res.Scrape.Detail != "ledger_error" {
		t.Errorf("Test after an unrecorded scrape: scrape %+v, want blocked/ledger_error", res.Scrape)
	}
	if n := profileHits.Load(); n != 1 {
		t.Errorf("profile page requested %d times, want 1: the unrecorded request has no cooldown behind it", n)
	}

	repair()
	res = runTrackerTest(d, tr)
	if res.Scrape.Status != "blocked" || res.Scrape.Detail != "cooldown" {
		t.Errorf("Test once the log takes writes again: scrape %+v, want blocked/cooldown", res.Scrape)
	}
	if n := profileHits.Load(); n != 1 {
		t.Errorf("profile page requested %d times, want 1", n)
	}
}
