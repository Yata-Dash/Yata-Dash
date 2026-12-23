package api

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

// TestShutDownTrackerCountsAsDisabled: a tracker that has shut down, though
// still switched on, is in no total, target list, digest, rule check or
// pathway. Its own entry keeps what Yata last had.
func TestShutDownTrackerCountsAsDisabled(t *testing.T) {
	d := testDeps(t)
	url := retiredSite(t, d)
	d.SetPaths(fixturePathwaysData(t))
	setIncludeDisabled(t, d, true)
	for _, tr := range []models.Tracker{
		{ID: "gone", Name: "Quiet Harbor", URL: url, Type: "unit3d", Enabled: true},
		{ID: "off", Name: "Off", URL: "https://off.invalid", Type: "unit3d", Enabled: false},
		{ID: "on", Name: "On", URL: "https://on.invalid", Type: "unit3d", Enabled: true},
	} {
		tr.Targets = map[string]string{"uploaded": "10 TiB"}
		if err := d.Cfg.AddTracker(tr); err != nil {
			t.Fatal(err)
		}
		if err := d.Stats.SaveAPI(tr.ID, map[string]any{"uploaded": "4.00 GiB", "downloaded": "2.00 GiB", "buffer": "2.00 GiB"}); err != nil {
			t.Fatal(err)
		}
		if err := d.DB.AddEvent(tr.ID, time.Now().Add(-24*time.Hour), "group_change", "User→Power User"); err != nil {
			t.Fatal(err)
		}
	}

	var sum struct {
		Totals   summaryTotals    `json:"totals"`
		Trackers []summaryTracker `json:"trackers"`
	}
	if err := json.Unmarshal([]byte(getJSON(t, d, "/api/summary")), &sum); err != nil {
		t.Fatal(err)
	}
	if got := sum.Totals; got.Trackers != 3 || got.Enabled != 1 || got.UploadedGiB != 4 || got.DownloadedGiB != 2 || got.BufferGiB != 2 {
		t.Errorf("totals = %+v, want 3 trackers, 1 enabled, and only its 4/2/2 GiB", got)
	}
	if gone := sum.Trackers[0]; gone.Status != "retired" || gone.Uploaded != "4.00 GiB" {
		t.Errorf("the shut-down tracker's own entry = %+v, want retired, with its stats", gone)
	}

	if got := highlightTargets(d); len(got) != 1 || got[0].TrackerID != "on" {
		t.Errorf("highlighted targets = %+v, want only the tracker in use", got)
	}
	if text, _ := buildDigest(d, time.Now()); strings.Contains(text, "Quiet Harbor") || strings.Count(text, "On") != 2 {
		t.Errorf("digest should have a line and an event for On, and nothing for Quiet Harbor:\n%s", text)
	}

	body := postJSON(t, NewRouter(d), "/api/notifications/dryrun", `{"match":"all","conditions":[{"field":"uploaded","op":">","value":"1 GiB"}]}`).Body.String()
	if strings.Contains(body, "gone") || !strings.Contains(body, `"tracker_id":"on"`) {
		t.Errorf("dry run = %s, want only the tracker in use", body)
	}

	// Even with disabled trackers let in, no path starts at a site that is gone.
	if got := mapUserTrackers(d); len(got) != 0 {
		t.Errorf("a pathway starts at a tracker that has shut down: %+v", got)
	}
}
