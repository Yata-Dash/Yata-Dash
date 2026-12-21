package api

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

// warnings comes through in every stored shape, and is omitted when unreported.
func TestSummaryReportsWarnings(t *testing.T) {
	d := testDeps(t)
	cases := []struct {
		id    string
		value any
		want  *float64
	}{
		{"wnum", 2.0, ptrFloat(2)},  // JSON number from an API
		{"wstr", "3", ptrFloat(3)},  // scraped text
		{"wzero", 0.0, ptrFloat(0)}, // zero is a real answer, not an absence
		{"wjunk", "n/a", nil},       // not a count
		{"wnone", nil, nil},         // not reported at all
	}
	for _, c := range cases {
		if err := d.Cfg.AddTracker(models.Tracker{ID: c.id, Name: c.id, URL: "https://" + c.id + ".invalid", Type: "unit3d", Enabled: true}); err != nil {
			t.Fatal(err)
		}
		fields := map[string]any{"ratio": 1.5}
		if c.value != nil {
			fields["warnings"] = c.value
		}
		if err := d.Stats.SaveAPI(c.id, fields); err != nil {
			t.Fatal(err)
		}
	}

	var out struct {
		Trackers []struct {
			ID       string   `json:"id"`
			Warnings *float64 `json:"warnings"`
		} `json:"trackers"`
	}
	if err := json.Unmarshal([]byte(getJSON(t, d, "/api/summary")), &out); err != nil {
		t.Fatal(err)
	}
	got := map[string]*float64{}
	for _, tr := range out.Trackers {
		got[tr.ID] = tr.Warnings
	}
	for _, c := range cases {
		g := got[c.id]
		switch {
		case c.want == nil && g != nil:
			t.Errorf("%s: warnings = %v, want omitted", c.id, *g)
		case c.want != nil && g == nil:
			t.Errorf("%s: warnings omitted, want %v", c.id, *c.want)
		case c.want != nil && *g != *c.want:
			t.Errorf("%s: warnings = %v, want %v", c.id, *g, *c.want)
		}
	}
}

// updated_at is when the tracker's totals were read. A qui pass or a typed-in
// join date since then doesn't make week-old numbers fresh.
func TestSummaryUpdatedAtIsTheTotalsTime(t *testing.T) {
	d := testDeps(t)
	now := time.Now().UTC().Truncate(time.Second)
	week, day := now.AddDate(0, 0, -7), now.AddDate(0, 0, -1)
	type layer struct {
		source models.Source
		at     time.Time
		fields map[string]any
	}
	api := layer{models.SourceAPI, week, map[string]any{"uploaded": "2.00 TiB", "ratio": 1.5}}
	qui := layer{models.SourceQUI, now, map[string]any{"qui_unregistered": 2}}
	cases := []struct {
		id     string
		layers []layer
		want   int64
	}{
		{"quiafter", []layer{api, qui}, week.Unix()},
		{"typedafter", []layer{api, {models.SourceManual, now, map[string]any{"join_date": "2024-01-01"}}}, week.Unix()},
		{"scrapedafter", []layer{api, {models.SourceScrape, day, map[string]any{"downloaded": "1.00 TiB"}}}, day.Unix()},
		{"typedtotals", []layer{{models.SourceManual, day, map[string]any{"ratio": "1.5"}}, qui}, day.Unix()},
		{"nototals", []layer{{models.SourceScrape, day, map[string]any{"group": "User"}}, qui}, day.Unix()},
		{"quionly", []layer{qui}, 0},
	}
	for _, c := range cases {
		if err := d.Cfg.AddTracker(models.Tracker{ID: c.id, Name: c.id, URL: "https://" + c.id + ".invalid", Type: "unit3d", Enabled: true}); err != nil {
			t.Fatal(err)
		}
		for _, l := range c.layers {
			if err := d.DB.ReplaceLayer(c.id, string(l.source), l.fields, l.at); err != nil {
				t.Fatal(err)
			}
		}
	}
	var out struct {
		Trackers []struct {
			ID        string `json:"id"`
			UpdatedAt int64  `json:"updated_at"`
		} `json:"trackers"`
	}
	if err := json.Unmarshal([]byte(getJSON(t, d, "/api/summary")), &out); err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, tr := range out.Trackers {
		got[tr.ID] = tr.UpdatedAt
	}
	for _, c := range cases {
		if at, ok := got[c.id]; !ok || at != c.want {
			t.Errorf("%s: updated_at = %d (listed %v), want %d", c.id, at, ok, c.want)
		}
	}
}

func ptrFloat(f float64) *float64 { return &f }

// Trackers with no API are counted in totals.no_api, not ok or issues, so a
// consumer comparing ok against enabled can tell them apart from failures.
func TestSummaryCountsNoAPITrackers(t *testing.T) {
	d := testDeps(t)
	for _, tr := range []models.Tracker{
		{ID: "na1", Name: "Scrape Only", URL: "https://scrapeonly.invalid", Type: "scrape_only", Enabled: true},
		{ID: "na2", Name: "Hand Kept", URL: "https://handkept.invalid", Type: models.TypeManual, Enabled: true},
		{ID: "na3", Name: "Off", URL: "https://off.invalid", Type: "scrape_only", Enabled: false},
	} {
		if err := d.Cfg.AddTracker(tr); err != nil {
			t.Fatal(err)
		}
	}
	var out struct {
		Totals struct {
			Enabled int `json:"enabled"`
			OK      int `json:"ok"`
			Issues  int `json:"issues"`
			NoAPI   int `json:"no_api"`
		} `json:"totals"`
	}
	if err := json.Unmarshal([]byte(getJSON(t, d, "/api/summary")), &out); err != nil {
		t.Fatal(err)
	}
	if got := out.Totals; got.Enabled != 2 || got.NoAPI != 2 || got.OK != 0 || got.Issues != 0 {
		t.Errorf("totals = %+v, want enabled 2, no_api 2, ok 0, issues 0", got)
	}
}
