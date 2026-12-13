package api

import (
	"encoding/json"
	"testing"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

// A disabled tracker is never contacted, but /api/stats still returns what Yata
// stored for it, so the dashboard can show it when its Disabled filter is on.
func TestDisabledTrackerStatsKeepStoredFields(t *testing.T) {
	d := testDeps(t)
	tr := models.Tracker{ID: "shelved", Name: "Shelved", URL: "https://shelved.invalid", Type: "unit3d", Enabled: false}
	if err := d.Cfg.AddTracker(tr); err != nil {
		t.Fatal(err)
	}
	if err := d.Stats.SaveAPI(tr.ID, map[string]any{"uploaded": "3.00 TiB", "username": "alice"}); err != nil {
		t.Fatal(err)
	}

	check := func(where string, got models.TrackerStatsResponse) {
		t.Helper()
		if got.ErrorKind != "disabled" {
			t.Errorf("%s: error kind = %q, want disabled", where, got.ErrorKind)
		}
		if got.Fields["uploaded"].Value != "3.00 TiB" || got.Fields["username"].Value != "alice" {
			t.Errorf("%s: stored fields not returned: %+v", where, got.Fields)
		}
		if got.APIUpdatedAt == 0 {
			t.Errorf("%s: the stored stats' date is missing", where)
		}
		if got.FetchedAt != 0 {
			t.Errorf("%s: fetched_at = %d, but nothing was fetched", where, got.FetchedAt)
		}
	}

	var bulk map[string]models.TrackerStatsResponse
	if err := json.Unmarshal([]byte(getJSON(t, d, "/api/stats")), &bulk); err != nil {
		t.Fatal(err)
	}
	check("/api/stats", bulk[tr.ID])

	var single models.TrackerStatsResponse
	if err := json.Unmarshal([]byte(getJSON(t, d, "/api/stats/"+tr.ID)), &single); err != nil {
		t.Fatal(err)
	}
	check("/api/stats/{id}", single)
	if single.ManualEntry {
		t.Error("an API tracker's stats are marked as typed in")
	}

	// Typed-in numbers still say so while the tracker is disabled.
	hand := models.Tracker{ID: "typed", Name: "Typed", URL: "https://typed.invalid", Type: models.TypeManual, Enabled: false}
	if err := d.Cfg.AddTracker(hand); err != nil {
		t.Fatal(err)
	}
	var typed models.TrackerStatsResponse
	if err := json.Unmarshal([]byte(getJSON(t, d, "/api/stats/"+hand.ID)), &typed); err != nil {
		t.Fatal(err)
	}
	if !typed.ManualEntry || typed.ErrorKind != "disabled" {
		t.Errorf("disabled manual tracker = %+v, want disabled and marked as typed in", typed)
	}
}

// The trackers list names each tracker's type, for the dashboard's Type filter.
func TestTrackerViewNamesItsType(t *testing.T) {
	d := testDeps(t)
	tt, ok := d.Reg.Type("unit3d")
	if !ok || tt.Label == "" {
		t.Fatal("the unit3d type has no label; the test proves nothing")
	}
	v := toView(d, models.Tracker{ID: "a", URL: "https://unlisted.invalid", Type: "unit3d", Enabled: true})
	if v.TypeLabel != tt.Label {
		t.Errorf("type_label = %q, want %q", v.TypeLabel, tt.Label)
	}
}
