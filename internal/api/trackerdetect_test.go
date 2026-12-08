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

// TestLooksLikeStats is the guard that stops detection adopting a type just
// because the request came back as JSON. Plenty of sites answer an unknown
// path with 200 and a one-key error body, and a field count alone reads that
// as a successful match — which is how a tracker ends up permanently mislabelled.
func TestLooksLikeStats(t *testing.T) {
	convincing := []map[string]any{
		{"username": "alice", "group": "PowerUser"},
		{"uploaded": "5.00 TiB", "downloaded": "1.00 TiB"},
		{"ratio": 5.0},
		{"seeding": 42.0},
		{"bonus_points": "1234.50"},
	}
	for _, fields := range convincing {
		if !looksLikeStats(fields) {
			t.Errorf("%v should be recognised as stats", fields)
		}
	}

	unconvincing := []map[string]any{
		{},
		{"error": "not found"},
		{"message": "Unauthenticated."},
		{"data": map[string]any{"username": "buried"}}, // envelope not unwrapped
		{"success": false},
		// Present but empty carries no information — a site echoing back the
		// field names it was asked for would otherwise pass.
		{"username": ""},
		{"ratio": nil},
	}
	for _, fields := range unconvincing {
		if looksLikeStats(fields) {
			t.Errorf("%v should NOT be accepted as stats", fields)
		}
	}
}

// TestDetectCandidatesAreReal: every candidate must be a type the registry
// knows and a fetcher handles, or detection would silently skip it.
func TestDetectCandidatesAreReal(t *testing.T) {
	d := testDeps(t)
	for _, key := range detectCandidates {
		tt, ok := d.Reg.Type(key)
		if !ok {
			t.Errorf("candidate type %q is not in the registry", key)
			continue
		}
		if tt.API.Kind == "none" {
			t.Errorf("candidate type %q has no API to probe", key)
		}
	}
	// The no-definition placeholder must never be probed — it exists to mean
	// "nothing is collected", so trying it would always look like a match.
	for _, key := range detectCandidates {
		if key == "unknown" {
			t.Error("the unknown type must not be a detection candidate")
		}
	}
}

// Detect saves the type it found and then runs the Test a saved tracker gets.
// Its scrape takes the lock and the scrape log, so a second Detect inside the
// cooldown leaves the profile page alone, and what it scraped is stored like
// any other scrape of the tracker.
func TestDetectScrapeCountsTowardTheLimitsAndIsStored(t *testing.T) {
	var profileHits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			fmt.Fprint(w, `{"username":"alice","group":"User","uploaded":400,"downloaded":100,"ratio":4}`)
			return
		}
		profileHits.Add(1)
		fmt.Fprint(w, `<html><body><table>
			<tr><td>Uploaded</td><td>1.00 TiB</td></tr>
			<tr><td>Ratio</td><td>2.50</td></tr>
		</table></body></html>`)
	}))
	t.Cleanup(ts.Close)
	d := testDeps(t)
	tr := models.Tracker{ID: "nodef", Name: "No Def", URL: ts.URL, APIKey: "k",
		Username: "alice", SessionCookie: "session=abc", Enabled: true}
	if err := d.Cfg.AddTracker(tr); err != nil {
		t.Fatal(err)
	}
	router := NewRouter(d)
	for i := range 2 {
		rec := postJSON(t, router, "/api/trackers/nodef/detect", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("detect %d: %d %s", i+1, rec.Code, rec.Body.String())
		}
		var resp detectResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if !resp.Applied || resp.Detected != "unit3d" {
			t.Fatalf("detect %d: %+v, want unit3d applied", i+1, resp)
		}
	}
	if n := profileHits.Load(); n != 1 {
		t.Errorf("two Detects requested the profile page %d times, want 1: the second is inside the cooldown", n)
	}
	if last, err := d.DB.LastScrape("nodef"); err != nil || last == 0 {
		t.Errorf("Detect's scrape is not in the scrape log: last=%d err=%v", last, err)
	}
	layer, err := d.DB.Layer("nodef", "scrape")
	if err != nil || layer["uploaded"].Value == nil {
		t.Errorf("Detect's scrape was not stored: layer=%v err=%v", layer, err)
	}
}
