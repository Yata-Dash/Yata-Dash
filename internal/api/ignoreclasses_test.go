package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

// A def's ignore_classes reach the scrape: the made-up site's rank helper
// repeats "Average seedtime" above the statistics.
func TestScrapeLeavesOutADefsIgnoredSections(t *testing.T) {
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `<html><body>
			<div class="helper"><p>Average seedtime <b>85 days / 90 days</b></p></div>
			<dl><dt>Average seedtime</dt><dd>2M 3W 4D</dd></dl></body></html>`)
	}))
	defer site.Close()
	d := testDeps(t)
	onlyDef(t, d, fmt.Sprintf(`{"schema_version":1,"key":"agreed","name":"Agreed","url":%q,"type":"unit3d",
		"approved_by":{"name":"alice","date":"2026-01-01"},"scrape":{"ignore_classes":["helper"]}}`, site.URL))
	tr := models.Tracker{ID: "agreed-1", Name: "Agreed", URL: site.URL, Type: "unit3d",
		Username: "alice", SessionCookie: "session=abc", Enabled: true}
	if err := d.Cfg.AddTracker(tr); err != nil {
		t.Fatal(err)
	}

	rec := postJSON(t, NewRouter(d), "/api/scrape/"+tr.ID, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("scrape -> %d: %s", rec.Code, rec.Body.String())
	}
	if got := mergedString(d, tr.ID, "avg_seed_time"); got != "2M 3W 4D" {
		t.Errorf("avg_seed_time = %q, want the statistics' own", got)
	}
}
