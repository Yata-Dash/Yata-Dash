package api

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/notify"
	"github.com/Yata-Dash/Yata-Dash/internal/stats"
	"github.com/Yata-Dash/Yata-Dash/internal/store"
)

// apiLayerWriteBreaker gives d a database of its own and returns a func that,
// once called, makes every write of a tracker's API layer fail, as a full disk
// or a locked database would.
func apiLayerWriteBreaker(t *testing.T, d *Deps) (breakWrites func()) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "yata.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	d.DB, d.Stats = db, stats.New(db)
	return func() {
		raw, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer raw.Close()
		if _, err := raw.Exec(`CREATE TRIGGER fail_api_layer BEFORE INSERT ON stat_layers
			WHEN NEW.source = 'api' BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
			t.Fatal(err)
		}
	}
}

// breakConfigSaves puts a non-empty folder where config.json is, so every
// config save fails at the final rename.
func breakConfigSaves(t *testing.T, d *Deps) {
	t.Helper()
	p := d.Cfg.Path()
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(p, "keep"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// A tracker that answers when its stats can't be stored is reported as a
// local store error, not as a fresh success, and the refresh gate repeats that
// until the next fetch. The tracker itself answered, so an "unreachable" rule
// doesn't fire.
func TestRefreshReportsAFailedStoreOfFetchedStats(t *testing.T) {
	var hits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/user" {
			http.NotFound(w, r)
			return
		}
		hits.Add(1)
		fmt.Fprint(w, `{"username":"alice","group":"User","uploaded":400,"downloaded":100,"ratio":4}`)
	}))
	defer ts.Close()

	d := testDeps(t)
	breakWrites := apiLayerWriteBreaker(t, d)
	laddered(t, d, ts.URL)
	if err := d.Cfg.UpdateNotifications(models.NotificationConfig{Rules: []models.AlertRule{{
		ID: "down", Name: "Tracker down", Enabled: true, Match: "any",
		Conditions: []models.Condition{{Field: "reachable", Op: "is_false"}},
	}}}); err != nil {
		t.Fatal(err)
	}
	d.Alerts = notify.New(d.Cfg, nil)
	d.Alerts.SetRecorder(NewAlertRecorder(d))
	tr := models.Tracker{ID: "store-fail", Name: "Ladder", URL: ts.URL, Type: "unit3d", APIKey: "k", Username: "alice", Enabled: true}
	if err := d.Cfg.AddTracker(tr); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lastFetchAt.Delete(tr.ID); lastFetchState.Delete(tr.ID) })

	if r := refreshTracker(d, tr, true); !r.OK {
		t.Fatalf("refresh before the failure: %+v", r)
	}
	breakWrites()

	r := refreshTracker(d, tr, true)
	if r.OK || r.ErrorKind != "store_error" {
		t.Errorf("refresh whose stats weren't stored: ok=%v error_kind=%q, want ok=false store_error", r.OK, r.ErrorKind)
	}
	if mergedFieldString(r.Fields, "group") != "User" {
		t.Errorf("the stored stats should still be served: %+v", r.Fields)
	}
	if n := decodeAlerts(t, getJSON(t, d, "/api/alerts")).Total; n != 0 {
		t.Errorf("%d alerts recorded; a tracker that answered is not unreachable", n)
	}

	again := refreshTracker(d, tr, false)
	if hits.Load() != 2 {
		t.Errorf("tracker hit %d times, want 2: the gate should hold the non-forced refresh", hits.Load())
	}
	if again.OK || again.ErrorKind != "store_error" {
		t.Errorf("gated refresh after the failure: ok=%v error_kind=%q, want ok=false store_error", again.OK, again.ErrorKind)
	}
}

// A tracker write whose config save fails answers 500, not "not found", and
// leaves the tracker as it was; a failed delete keeps its history too.
func TestTrackerWritesReportAFailedConfigSave(t *testing.T) {
	d := testDeps(t)
	router := NewRouter(d)
	if err := d.Cfg.AddTracker(models.Tracker{ID: "t1", Name: "alpha", URL: "https://alpha.example.com", Type: "unit3d", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := d.Stats.SaveAPI("t1", map[string]any{"ratio": 2.5}); err != nil {
		t.Fatal(err)
	}
	if code := sendJSON(t, router, http.MethodDelete, "/api/trackers/nope", ""); code != http.StatusNotFound {
		t.Errorf("delete of an unknown tracker = %d, want 404", code)
	}

	breakConfigSaves(t, d)
	if code := sendJSON(t, router, http.MethodDelete, "/api/trackers/t1", ""); code != http.StatusInternalServerError {
		t.Errorf("delete with a failing save = %d, want 500", code)
	}
	if _, ok := d.Cfg.Tracker("t1"); !ok {
		t.Error("the tracker is gone although its removal was never saved")
	}
	if d.Stats.LayerUpdatedAt("t1", models.SourceAPI) == 0 {
		t.Error("the tracker's stats were deleted although the tracker was kept")
	}

	if code := sendJSON(t, router, http.MethodPost, "/api/trackers/t1/logged-in", ""); code != http.StatusInternalServerError {
		t.Errorf("recording a login with a failing save = %d, want 500", code)
	}
	if got, _ := d.Cfg.Tracker("t1"); got.LastLoginAt != "" {
		t.Errorf("a login that was never saved is recorded: %q", got.LastLoginAt)
	}
}

// Removing a tracker whose stored data can't be deleted changes nothing: the
// tracker stays with all its history, so removing it again works once the
// store does. (Removing the tracker first used to leave history behind that
// no tracker owned and nothing could reach.)
func TestFailedTrackerRemovalCanBeRetried(t *testing.T) {
	d := testDeps(t)
	path := filepath.Join(t.TempDir(), "yata.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	d.DB, d.Stats = db, stats.New(db)
	RefuseRemovedTrackers(d)
	if err := d.Cfg.AddTracker(models.Tracker{ID: "kept", Name: "Kept", URL: "https://kept.example.com", Type: "unit3d"}); err != nil {
		t.Fatal(err)
	}
	if err := d.Stats.SaveAPI("kept", map[string]any{"uploaded": 400.0}); err != nil {
		t.Fatal(err)
	}
	if err := d.DB.RecordScrape("kept", time.Now(), true, ""); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	// The stat layers are deleted first, the scrape log later: fail the later.
	if _, err := raw.Exec(`CREATE TRIGGER keep_scrape_log BEFORE DELETE ON scrape_log
		BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}

	del := func() int {
		rec := httptest.NewRecorder()
		NewRouter(d).ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/trackers/kept", nil))
		return rec.Code
	}
	if code := del(); code != http.StatusInternalServerError {
		t.Fatalf("delete = %d, want 500: the history could not be deleted", code)
	}
	if _, ok := d.Cfg.Tracker("kept"); !ok {
		t.Error("the tracker was removed although its history could not be")
	}
	if layer, err := d.DB.Layer("kept", "api"); err != nil || len(layer) == 0 {
		t.Errorf("part of the stored data was deleted: api layer %v, %v", layer, err)
	}

	if _, err := raw.Exec(`DROP TRIGGER keep_scrape_log`); err != nil {
		t.Fatal(err)
	}
	if code := del(); code != http.StatusOK {
		t.Fatalf("retried delete = %d, want 200", code)
	}
	if _, ok := d.Cfg.Tracker("kept"); ok {
		t.Error("the tracker is still configured after the retry")
	}
	if layer, _ := d.DB.Layer("kept", "api"); len(layer) != 0 {
		t.Errorf("stat layer left after the retry: %v", layer)
	}
	if last, _ := d.DB.LastScrape("kept"); last != 0 {
		t.Errorf("scrape log left after the retry: last=%d", last)
	}
}

// A Test whose answer can't be stored says so: the tracker works, but what it
// sent was not kept, which plain "Working" would hide.
func TestTrackerTestReportsAFailedStore(t *testing.T) {
	d, tr, raw := storeFailureFixture(t, "unstored")
	failInserts(t, raw, "stat_layers")

	res := runTrackerTest(d, tr)
	if res.API.Status != "ok" || res.API.Detail != "store_error" {
		t.Errorf("API check = %+v, want ok/store_error", res.API)
	}
	if res.Scrape.Status != "ok" || res.Scrape.Detail != "store_error" {
		t.Errorf("scrape check = %+v, want ok/store_error", res.Scrape)
	}
}

// storeFailureFixture is a tracker at a site that answers its API and profile
// page, with a database of its own that the test can break.
func storeFailureFixture(t *testing.T, id string) (*Deps, models.Tracker, *sql.DB) {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			fmt.Fprint(w, `{"username":"alice","group":"User","uploaded":400,"downloaded":100,"ratio":4}`)
			return
		}
		fmt.Fprint(w, `<html><body><table>
			<tr><td>Uploaded</td><td>1.00 TiB</td></tr>
			<tr><td>Ratio</td><td>2.50</td></tr>
		</table></body></html>`)
	}))
	t.Cleanup(ts.Close)
	d := testDeps(t)
	laddered(t, d, ts.URL)
	path := filepath.Join(t.TempDir(), "yata.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	d.DB, d.Stats = db, stats.New(db)
	tr := models.Tracker{ID: id, Name: "Ladder", URL: ts.URL, Type: "unit3d", APIKey: "k",
		Username: "alice", SessionCookie: "session=abc", Enabled: true}
	if err := d.Cfg.AddTracker(tr); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lastFetchAt.Delete(id) })
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { raw.Close() })
	return d, tr, raw
}

// failInserts makes every insert into table fail, as a full disk would.
func failInserts(t *testing.T, raw *sql.DB, table string) {
	t.Helper()
	if _, err := raw.Exec(`CREATE TRIGGER fail_` + table + ` BEFORE INSERT ON ` + table + `
		BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
}

// A Test whose results can't be stored, and whose outcome can't be recorded
// either, still reads "not stored" when the table reloads, instead of going
// back to the earlier outcome as if nothing had happened.
func TestUnrecordedTestOutcomeSurvivesAReload(t *testing.T) {
	d, tr, raw := storeFailureFixture(t, "unrecorded")
	router := NewRouter(d)
	if rec := postJSON(t, router, "/api/trackers/unrecorded/test", ""); rec.Code != http.StatusOK {
		t.Fatalf("first Test = %d %s", rec.Code, rec.Body.String())
	}
	if api := currentTestStatus(d)[tr.ID].API; api.Status != "ok" || api.Detail != "" {
		t.Fatalf("after a Test that worked: %+v", api)
	}

	failInserts(t, raw, "stat_layers")
	failInserts(t, raw, "tracker_checks")
	lastFetchAt.Delete(tr.ID)
	if rec := postJSON(t, router, "/api/trackers/unrecorded/test", ""); rec.Code != http.StatusOK {
		t.Fatalf("second Test = %d %s", rec.Code, rec.Body.String())
	}
	if api := currentTestStatus(d)[tr.ID].API; api.Status != "ok" || api.Detail != "store_error" {
		t.Errorf("the table reloads %+v, want the Test's ok/store_error", api)
	}
}

// A refresh whose stats can't be stored shows in the table as not stored,
// like a Test does, rather than as plain Working.
func TestRefreshThatCannotStoreShowsInTheTable(t *testing.T) {
	d, tr, raw := storeFailureFixture(t, "refresh-unstored")
	failInserts(t, raw, "stat_layers")
	if r := refreshTracker(d, tr, true); r.ErrorKind != "store_error" {
		t.Fatalf("refresh = %+v, want store_error", r)
	}
	if api := currentTestStatus(d)[tr.ID].API; api.Status != "ok" || api.Detail != "store_error" {
		t.Errorf("the table shows %+v, want ok/store_error", api)
	}
}

// When the last outcomes can't be read, the stats GETs fail rather than
// answer without them, which would report a failing tracker as fine.
func TestStatsGETFailsWhenOutcomesCannotBeRead(t *testing.T) {
	d, tr, raw := storeFailureFixture(t, "unreadable")
	if err := d.DB.RecordCheck(store.Check{TrackerID: tr.ID, Channel: "api", Status: "fail", Detail: "http_500"}); err != nil {
		t.Fatal(err)
	}
	router := NewRouter(d)
	if got := getJSON(t, d, "/api/stats/"+tr.ID); !strings.Contains(got, `"error_kind":"http_500"`) {
		t.Fatalf("before: %s, want the failure", got)
	}
	if _, err := raw.Exec(`ALTER TABLE tracker_checks RENAME TO tracker_checks_gone`); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/stats", "/api/stats/" + tr.ID} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "store_error") {
			t.Errorf("GET %s with the outcomes unreadable = %d %s, want 500 store_error", path, rec.Code, rec.Body.String())
		}
	}
}
