package api

import (
	"testing"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/notify"
	"github.com/Yata-Dash/Yata-Dash/internal/store"
)

// deadTracker is one nothing answers for, with a key.
func deadTracker(t *testing.T, d *Deps, id string) models.Tracker {
	t.Helper()
	tr := models.Tracker{ID: id, Name: "Ladder", URL: "http://127.0.0.1:1", Type: "unit3d", APIKey: "k", Enabled: true}
	if err := d.Cfg.AddTracker(tr); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lastFetchAt.Delete(id); lastFetchState.Delete(id) })
	return tr
}

// A key that is missing is not an outage, and taking it away during one is not
// the end of it either.
func TestMissingKeyIsNeitherDownNorBack(t *testing.T) {
	d := testDeps(t)
	rule := func(id, op string) models.AlertRule {
		return models.AlertRule{ID: id, Name: id, Enabled: true, Match: "all",
			Conditions: []models.Condition{{Field: "reachable", Op: op}}}
	}
	if err := d.Cfg.UpdateNotifications(models.NotificationConfig{
		Rules: []models.AlertRule{rule("down", "is_false"), rule("back", "is_true")}}); err != nil {
		t.Fatal(err)
	}
	d.Alerts = notify.New(d.Cfg, nil)
	d.Alerts.SetRecorder(NewAlertRecorder(d))
	tr := deadTracker(t, d, "health-key")
	keyless := tr
	keyless.APIKey = ""
	d.Alerts.Evaluate(tr, nil, true, notify.TrendContext{}) // it was up

	alerts := func(step string, use models.Tracker, wantKind string, want int) {
		t.Helper()
		if r := refreshTracker(d, use, true); r.ErrorKind != wantKind {
			t.Fatalf("%s: error_kind %q, want %q", step, r.ErrorKind, wantKind)
		}
		if n := decodeAlerts(t, getJSON(t, d, "/api/alerts")).Total; n != want {
			t.Errorf("%s: %d alerts, want %d", step, n, want)
		}
	}
	alerts("key missing", keyless, "no_key", 0)
	alerts("down", tr, "connection_error", 1)
	alerts("key missing while down", keyless, "no_key", 1)
}

// The summary and the stats say the same of a tracker, also after a restart
// and after a Test.
func TestSummaryAndStatsAgreeOnStatus(t *testing.T) {
	d := testDeps(t)
	tr := deadTracker(t, d, "health-status")
	if err := d.Stats.SaveAPI(tr.ID, map[string]any{"ratio": 2.0}); err != nil {
		t.Fatal(err)
	}
	check := func(step, wantStatus, wantKind string) {
		t.Helper()
		checks, err := d.DB.Checks()
		if err != nil {
			t.Fatal(err)
		}
		status, kind := trackerStatus(d, tr, checks[tr.ID])
		resp := storedTrackerStats(d, tr, checks[tr.ID])
		if status != wantStatus || kind != wantKind || resp.ErrorKind != wantKind {
			t.Errorf("%s: summary %s/%q, stats %q; want %s/%q", step, status, kind, resp.ErrorKind, wantStatus, wantKind)
		}
	}
	check("never contacted", "unknown", "")
	refreshTracker(d, tr, true)
	check("failed", "error", "connection_error")
	lastFetchState.Delete(tr.ID)
	check("restarted", "error", "connection_error")
	storeTestResult(d, tr.ID, TrackerTestResult{API: CheckResult{Status: "ok"}, TestedAt: time.Now().Unix()})
	check("passed a Test", "ok", "")
}

// The reason given for a dead API is the API's, not that of the scrape after it.
func TestAPIDownKindIsTheAPIs(t *testing.T) {
	d := testDeps(t)
	now := time.Now().UTC()
	for _, c := range []struct{ source, kind string }{{"scrape", ""}, {"api", "http_500"}, {"scrape", "session_expired"}} {
		if err := d.DB.RecordConnection("t1", now, c.kind == "", c.kind, c.source); err != nil {
			t.Fatal(err)
		}
	}
	verdict := func(days []store.ConnectionDay) connVerdict {
		return buildUptime(days, now.Truncate(24*time.Hour).Unix())
	}
	days, err := d.DB.ConnectionDaily(nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if v := verdict(days); !v.APIDown || v.APIDownKind != "http_500" || v.LastKind != "session_expired" {
		t.Errorf("verdict = %+v, want the API down with http_500", v)
	}
}
