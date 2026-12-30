package api

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/notify"
	"github.com/Yata-Dash/Yata-Dash/internal/pathways"
	"github.com/Yata-Dash/Yata-Dash/internal/store"
)

// A pinned path's next hop crossing into "every requirement met" is the one
// moment on a path that is news, and it has to reach the notification centre
// through the same edge rules as target_met: prime silently, fire once on the
// transition, stay quiet after.
func TestPinnedPathReadyFiresOnceOnTheTransition(t *testing.T) {
	d := testDeps(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "routes.json")
	raw := `{
		"schema_version": 1,
		"source": {"name": "test", "url": "https://test.invalid", "license": "test"},
		"routes": [
			{"from": "QuietHarbor", "to": "TargetX", "days": 0, "reqs": "1 TiB", "active": true}
		],
		"unlocks": {}
	}`
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	data, err := pathways.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	d.SetPaths(data)

	owner := models.Tracker{ID: "own1", Name: "Owner", URL: "https://quietharbor.invalid", Enabled: true}
	if err := d.Cfg.AddTracker(owner); err != nil {
		t.Fatal(err)
	}
	s := d.Cfg.Settings()
	s.PathwayPins = []models.PathwayPin{{Hops: []string{"QuietHarbor", "TargetX"}}}
	if err := d.Cfg.UpdateSettings(s); err != nil {
		t.Fatal(err)
	}
	if err := d.Cfg.UpdateNotifications(models.NotificationConfig{
		Rules: []models.AlertRule{{
			ID: "r1", Name: "Pinned path requirements met", Enabled: true, Match: "all",
			Conditions: []models.Condition{{Field: "pathway_ready", Op: "is_true"}},
		}},
	}); err != nil {
		t.Fatal(err)
	}
	d.Alerts = notify.New(d.Cfg, nil)
	d.Alerts.SetRecorder(NewAlertRecorder(d))

	pass := func(uploaded string) int {
		t.Helper()
		if err := d.Stats.SaveAPI(owner.ID, map[string]any{"uploaded": uploaded, "downloaded": "100 GiB", "ratio": "5.0"}); err != nil {
			t.Fatal(err)
		}
		merged, err := d.Stats.Merged(owner.ID)
		if err != nil {
			t.Fatal(err)
		}
		evaluateTrackerPins(d, owner, merged, nil, notify.TrendContext{}, nil)
		return decodeAlerts(t, getJSON(t, d, "/api/alerts")).Total
	}

	if n := pass("500 GiB"); n != 0 {
		t.Fatalf("first sighting fired %d alert(s) — must prime silently", n)
	}
	if n := pass("2 TiB"); n != 1 {
		t.Fatalf("crossing into ready fired %d alert(s), want 1", n)
	}
	if n := pass("3 TiB"); n != 1 {
		t.Fatalf("still ready re-fired: %d alert(s), want 1", n)
	}
	got := decodeAlerts(t, getJSON(t, d, "/api/alerts"))
	if len(got.Alerts) != 1 || got.Alerts[0].TrackerID != owner.ID {
		t.Fatalf("alert = %+v, want one for the owner tracker", got.Alerts)
	}
	if !strings.Contains(got.Alerts[0].Body, "TargetX") {
		t.Errorf("body %q should name the destination", got.Alerts[0].Body)
	}
	t.Log(got.Alerts[0].Body)
}

// Unpinning everything must make the engine forget: a chain pinned again
// later is a first sighting, not a continuation of a state from before.
func TestUnpinningEverythingForgetsPinState(t *testing.T) {
	d := testDeps(t)
	d.Alerts = notify.New(d.Cfg, nil)
	d.Alerts.SetRecorder(NewAlertRecorder(d))
	owner := models.Tracker{ID: "own1", Name: "Owner", URL: "https://quietharbor.invalid", Enabled: true}
	_ = d.Cfg.AddTracker(owner)

	// Seed the engine with a remembered "not ready" for a chain.
	d.Alerts.EvaluatePins(owner, models.MergedStats{}, []notify.PinRow{{Key: "A → B", TrackerID: owner.ID, Ready: false}}, notify.TrendContext{})
	// No pins in settings → the refresh path must clear it, not skip it.
	evaluateTrackerPins(d, owner, models.MergedStats{}, nil, notify.TrendContext{}, nil)
	// Re-pinned and immediately ready: a first sighting primes, never fires.
	if err := d.Cfg.UpdateNotifications(models.NotificationConfig{Rules: []models.AlertRule{{
		ID: "r1", Name: "Ready", Enabled: true, Match: "all",
		Conditions: []models.Condition{{Field: "pathway_ready", Op: "is_true"}}}}}); err != nil {
		t.Fatal(err)
	}
	d.Alerts.EvaluatePins(owner, models.MergedStats{}, []notify.PinRow{{Key: "A → B", TrackerID: owner.ID, Ready: true}}, notify.TrendContext{})
	if _, n, _ := d.DB.Alerts(store.AlertQuery{}); n != 0 {
		t.Fatalf("re-pinned chain fired off a stale state: %d alert(s)", n)
	}
}

// A pin is still pinned while the pathways data can't be read.
func TestPinSurvivesUnreadablePathways(t *testing.T) {
	d := testDeps(t) // which has no pathways loaded
	if err := d.Cfg.UpdateNotifications(models.NotificationConfig{Rules: []models.AlertRule{{
		ID: "r1", Name: "Ready", Enabled: true, Match: "all",
		Conditions: []models.Condition{{Field: "pathway_ready", Op: "is_true"}}}}}); err != nil {
		t.Fatal(err)
	}
	set := d.Cfg.Settings()
	set.PathwayPins = []models.PathwayPin{{Hops: []string{"A", "B"}}}
	if err := d.Cfg.UpdateSettings(set); err != nil {
		t.Fatal(err)
	}
	d.Alerts = notify.New(d.Cfg, nil)
	d.Alerts.SetRecorder(NewAlertRecorder(d))
	tr := models.Tracker{ID: "own1", Name: "Owner"}
	row := func(ready bool) {
		d.Alerts.EvaluatePins(tr, nil, []notify.PinRow{{Key: "A → B", TrackerID: tr.ID, Ready: ready}}, notify.TrendContext{})
	}
	row(false)
	evaluateTrackerPins(d, tr, nil, nil, notify.TrendContext{}, nil)
	row(true)
	if _, n, _ := d.DB.Alerts(store.AlertQuery{}); n != 1 {
		t.Errorf("%d alerts, want 1", n)
	}
}

// Nor is a pin forgotten while its route is inactive or gone from the data: what
// became ready meanwhile is announced once the route is back.
func TestPinSurvivesARouteThatGoesAway(t *testing.T) {
	route := func(to, active string) string {
		return `{"schema_version": 1, "routes": [{"from": "QuietHarbor", "to": "` + to + `", "days": 0, "reqs": "1 TiB", "active": ` + active + `}]}`
	}
	for name, away := range map[string]string{"inactive": route("TargetX", "false"), "gone": route("Elsewhere", "true")} {
		t.Run(name, func(t *testing.T) {
			d := testDeps(t)
			owner := models.Tracker{ID: "own1", Name: "Owner", URL: "https://quietharbor.invalid", Enabled: true}
			set := d.Cfg.Settings()
			set.PathwayPins = []models.PathwayPin{{Hops: []string{"QuietHarbor", "TargetX"}}}
			if err := errors.Join(d.Cfg.AddTracker(owner), d.Cfg.UpdateSettings(set),
				d.Cfg.UpdateNotifications(models.NotificationConfig{Rules: []models.AlertRule{{
					ID: "r1", Name: "Ready", Enabled: true, Match: "all",
					Conditions: []models.Condition{{Field: "pathway_ready", Op: "is_true"}}}}})); err != nil {
				t.Fatal(err)
			}
			d.Alerts = notify.New(d.Cfg, nil)
			var sent countRecorder // the list itself keeps one unread alert per rule and tracker
			d.Alerts.SetRecorder(&sent)
			pass := func(step, routes, uploaded string, want int) {
				t.Helper()
				paths, err := pathways.Parse([]byte(routes))
				if err != nil {
					t.Fatal(err)
				}
				d.SetPaths(paths)
				if err := d.Stats.SaveAPI(owner.ID, map[string]any{"uploaded": uploaded}); err != nil {
					t.Fatal(err)
				}
				merged, err := d.Stats.Merged(owner.ID)
				if err != nil {
					t.Fatal(err)
				}
				evaluateTrackerPins(d, owner, merged, nil, notify.TrendContext{}, nil)
				if int(sent) != want {
					t.Errorf("%s: %d alerts, want %d", step, sent, want)
				}
			}
			pass("not ready", route("TargetX", "true"), "500 GiB", 0)
			pass("route away", away, "2 TiB", 0)
			pass("back and ready", route("TargetX", "true"), "2 TiB", 1)
			pass("away again", away, "2 TiB", 1)
			pass("back, already announced", route("TargetX", "true"), "2 TiB", 1)
		})
	}
}
