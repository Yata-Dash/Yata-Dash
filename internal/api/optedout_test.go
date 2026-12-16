package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/defs"
	"github.com/Yata-Dash/Yata-Dash/internal/fetch"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/pathways"
	"github.com/Yata-Dash/Yata-Dash/internal/store"
)

// optOutDeps has three trackers with stats, history, a rank change, an alert
// and a pathway each: one in use, one with a definition, and one added by hand
// and switched off. optOuts is what defs/optout.json holds.
func optOutDeps(t *testing.T, optOuts string) *Deps {
	t.Helper()
	d := testDeps(t)
	dir := t.TempDir()
	unit3d, err := os.ReadFile("../../defs/types/unit3d.json")
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"types/unit3d.json":         string(unit3d),
		"trackers/quietharbor.json": `{"schema_version":1,"key":"quietharbor","name":"Quiet Harbor","abbr":"QH","url":"https://quietharbor.invalid","type":"unit3d"}`,
		"optout.json":               optOuts,
		"routes.json": `{"schema_version":1,"source":{"name":"test","url":"https://test.invalid","license":"test"},"unlocks":{},"routes":[
			{"from":"QuietHarbor","to":"TargetX","days":0,"reqs":"None","active":true},
			{"from":"OnSite","to":"SilentPier","days":0,"reqs":"None","active":true},
			{"from":"OnSite","to":"TargetX","days":0,"reqs":"None","active":true}]}`,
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
	if d.Paths, err = pathways.Load(filepath.Join(dir, "routes.json")); err != nil {
		t.Fatal(err)
	}
	s := d.Cfg.Settings()
	s.PathwaysIncludeDisabled = true
	s.PathwayPins = []models.PathwayPin{{Hops: []string{"QuietHarbor", "TargetX"}}, {Hops: []string{"OnSite", "TargetX"}}}
	if err := d.Cfg.UpdateSettings(s); err != nil {
		t.Fatal(err)
	}

	for _, tr := range []models.Tracker{
		{ID: "on1", Name: "OnSite", URL: "https://onsite.invalid", Type: "unit3d", Enabled: true},
		{ID: "gone1", URL: "https://quietharbor.invalid", Type: "unit3d", Enabled: true},
		{ID: "hand1", Name: "My Pier", URL: "https://www.silentpier.invalid:8443/", Type: models.TypeManual, Username: "alice", Enabled: false},
	} {
		tr.Targets = map[string]string{"uploaded": "10 TiB"}
		if err := d.Cfg.AddTracker(tr); err != nil {
			t.Fatal(err)
		}
		if err := d.Stats.SaveAPI(tr.ID, map[string]any{"uploaded": "7.00 GiB", "downloaded": "2.00 GiB", "group": "Power User"}); err != nil {
			t.Fatal(err)
		}
		merged, err := d.Stats.Merged(tr.ID)
		if err != nil {
			t.Fatal(err)
		}
		yesterday := time.Now().Add(-24 * time.Hour)
		for _, err := range []error{
			d.Stats.RecordHistory(tr.ID, merged),
			d.DB.RecordConnection(tr.ID, yesterday, true, "", "api"),
			d.DB.AddEvent(tr.ID, yesterday, "group_change", "User→Power User"),
			d.DB.AddEvent(tr.ID, yesterday, "connection_api", "down:timeout"),
			d.DB.AddAlert(store.Alert{At: yesterday.Unix(), RuleID: "r-" + tr.ID, RuleName: "Rule", TrackerID: tr.ID, TrackerName: trackerLabel(d, tr), Title: "t"}),
		} {
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	return d
}

const harborAndPier = `[{"name":"Quiet Harbor","host":"quietharbor.invalid","note":"Asked in May."},{"name":"Silent Pier","host":"silentpier.invalid"}]`

// optedOutMarks are what would give an opted-out tracker of optOutDeps away.
var optedOutMarks = []string{"gone1", "hand1", "Quiet Harbor", "QuietHarbor", "My Pier", "SilentPier", "silentpier"}

// TestOptedOutTrackerIsShownNowhere: once a tracker's operator asks not to be
// supported, nothing of it is returned, its old history included, whether it
// has a definition or was added by hand.
func TestOptedOutTrackerIsShownNowhere(t *testing.T) {
	d := optOutDeps(t, harborAndPier)
	for _, c := range []struct {
		path string
		on   string // what shows the tracker in use is still there
	}{
		{"/api/stats", "on1"},
		{"/api/summary", "on1"},
		{"/api/highlights", "on1"},
		{"/api/history/series?range=all&granularity=fine&fields=uploaded,uptime,rank", "on1"},
		{"/api/history/series?range=all&granularity=fine&fields=uploaded,uptime,rank&trackers=gone1,hand1", ""},
		{"/api/history/export.csv", "OnSite"},
		{"/api/scrape-status", "on1"},
		{"/api/trackers/test-status", ""},
		{"/api/alerts", "on1"},
		{"/api/alerts?tracker=gone1", ""},
		{"/api/pathways/targets", "TargetX"},
		{"/api/pathways/paths?target=TargetX", "OnSite"},
		{"/api/pathways/from?tracker=on1", "TargetX"},
		{"/api/pathways/pinned", "OnSite"},
		{"/api/notifications/digest/preview", "OnSite"},
	} {
		body := getJSON(t, d, c.path)
		if !strings.Contains(body, c.on) {
			t.Errorf("%s lost the tracker in use: %s", c.path, body)
		}
		for _, mark := range optedOutMarks {
			if strings.Contains(body, mark) {
				t.Errorf("%s shows an opted-out tracker (%s): %s", c.path, mark, body)
			}
		}
	}

	var alerts alertsResponse
	if err := json.Unmarshal([]byte(getJSON(t, d, "/api/alerts")), &alerts); err != nil {
		t.Fatal(err)
	}
	if alerts.Total != 1 || alerts.Unread != 1 || len(alerts.Sources) != 1 {
		t.Errorf("alerts: total %d, unread %d, sources %v, want the one of the tracker in use", alerts.Total, alerts.Unread, alerts.Sources)
	}
	var sum struct {
		Totals summaryTotals `json:"totals"`
	}
	if err := json.Unmarshal([]byte(getJSON(t, d, "/api/summary")), &sum); err != nil {
		t.Fatal(err)
	}
	if sum.Totals.Trackers != 1 || sum.Totals.UploadedGiB != 7 {
		t.Errorf("summary totals = %+v, want one tracker's 7 GiB", sum.Totals)
	}

	router := NewRouter(d)
	for _, r := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/stats/gone1", ""},
		{http.MethodPost, "/api/stats/gone1/refresh", ""},
		{http.MethodPost, "/api/scrape/gone1", ""},
		{http.MethodPost, "/api/logins", `{"url":"https://silentpier.invalid/torrents"}`},
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(r.method, r.path, strings.NewReader(r.body)))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s %s = %d %s, want 404", r.method, r.path, rec.Code, rec.Body)
		}
	}
}

// TestOptedOutTrackerKeepsABareRow: Settings → Trackers still gets its name,
// so the user can see why it went and delete it, and nothing else. Its data
// is kept, and back if the tracker comes off the list.
func TestOptedOutTrackerKeepsABareRow(t *testing.T) {
	d := optOutDeps(t, harborAndPier)
	var rows []map[string]any
	if err := json.Unmarshal([]byte(getJSON(t, d, "/api/trackers")), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("got %d rows, want all 3", len(rows))
	}
	for i, want := range []map[string]any{
		{"id": "gone1", "name": "Quiet Harbor", "opted_out": true, "opted_out_note": "Asked in May."},
		{"id": "hand1", "name": "My Pier", "opted_out": true},
	} {
		for key, got := range rows[i+1] {
			switch got {
			case nil, "", false, float64(0):
				continue
			}
			if got != want[key] {
				t.Errorf("row %v has %s = %v, want %v", want["id"], key, got, want[key])
			}
			delete(want, key)
		}
		if len(want) > 0 {
			t.Errorf("row %d lacks %v", i+1, want)
		}
	}

	back := optOutDeps(t, `[]`)
	d.Reg = back.Reg
	if got := storedTrackerStats(d, d.Cfg.Trackers()[1], nil); got.Fields["uploaded"].Value != "7.00 GiB" {
		t.Errorf("off the list again, its stats = %+v, want what was stored", got.Fields)
	}
	if body := getJSON(t, d, "/api/history/series?range=all&granularity=fine&trackers=gone1"); !strings.Contains(body, `"uploaded"`) {
		t.Errorf("off the list again, its history is gone: %s", body)
	}
}

// TestDeletedOptedOutTrackerLeavesNoAlerts: alerts outlive a tracker that is
// deleted, or left out of an imported config, but not an opted-out one's,
// which nothing would hide any more.
func TestDeletedOptedOutTrackerLeavesNoAlerts(t *testing.T) {
	d := optOutDeps(t, harborAndPier)
	router := NewRouter(d)
	for _, id := range []string{"gone1", "on1"} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/trackers/"+id, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("deleting %s = %d %s", id, rec.Code, rec.Body)
		}
	}
	if rec := postJSON(t, router, "/api/config/import", `{"trackers":[],"settings":{}}`); rec.Code != http.StatusOK {
		t.Fatalf("import = %d %s", rec.Code, rec.Body)
	}
	body := getJSON(t, d, "/api/alerts")
	for _, mark := range optedOutMarks {
		if strings.Contains(body, mark) {
			t.Errorf("a deleted opted-out tracker's alert is back (%s): %s", mark, body)
		}
	}
	if !strings.Contains(body, `"tracker_id":"on1"`) {
		t.Errorf("a deleted tracker's alert should stay: %s", body)
	}
}

// TestOptedOutSiteUnderAnother: a login on an opted-out site isn't recorded
// for the tracker whose site it is a subdomain of.
func TestOptedOutSiteUnderAnother(t *testing.T) {
	d := optOutDeps(t, `[{"name":"Sub","host":"sub.onsite.invalid"}]`)
	if err := d.Cfg.AddTracker(models.Tracker{ID: "sub1", Name: "Sub", URL: "https://sub.onsite.invalid", Type: "unit3d", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	for page, want := range map[string]int{
		"https://sub.onsite.invalid/torrents":   http.StatusNotFound,
		"https://forum.onsite.invalid/torrents": http.StatusOK,
	} {
		if rec := postJSON(t, NewRouter(d), "/api/logins", `{"url":"`+page+`"}`); rec.Code != want {
			t.Errorf("a login on %s = %d %s, want %d", page, rec.Code, rec.Body, want)
		}
	}
}

// TestOptedOutPathwayFoundByTheUsersName: the pathways know the tracker by the
// name the user gave it, not by the opt-out's.
func TestOptedOutPathwayFoundByTheUsersName(t *testing.T) {
	d := optOutDeps(t, `[{"name":"Private Site","host":"private.invalid"}]`)
	if err := d.Cfg.AddTracker(models.Tracker{ID: "p1", Name: "SilentPier", URL: "https://private.invalid", Type: models.TypeManual, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if names := pathData(d).Names(); len(names) != 3 || slices.Contains(names, "SilentPier") {
		t.Errorf("pathway names = %v, want every one but SilentPier", names)
	}
}
