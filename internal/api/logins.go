// logins.go — recording a login from outside the dashboard: a browser script
// that knows which site it is on, with an API token given accessLogins.
package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

// loginRepeatAge is how soon after a recorded login another one is ignored. A
// script that reports on every page view would otherwise rewrite the config
// each time, and deadlines are counted in days.
const loginRepeatAge = time.Hour

// POST /api/logins {"url": "https://tracker.example/any/page"} or
// {"tracker_id": "..."} — the user is logged in to that tracker now. Unlike
// the dashboard's own button it can't set another time or clear the record.
func recordLoginBySite(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			URL       string `json:"url"`
			TrackerID string `json:"tracker_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			jsonError(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		var found []models.Tracker
		switch {
		case body.TrackerID != "":
			if t, ok := shownTracker(d, body.TrackerID); ok {
				found = append(found, t)
			}
		case body.URL != "":
			found = trackersAt(d, body.URL)
		default:
			jsonError(w, "url_or_tracker_id_required", http.StatusBadRequest)
			return
		}
		if len(found) == 0 {
			jsonError(w, "no_such_tracker", http.StatusNotFound)
			return
		}
		if len(found) > 1 {
			jsonError(w, "several_trackers_match", http.StatusConflict)
			return
		}

		t := found[0]
		now := time.Now()
		last, err := time.Parse(time.RFC3339, t.LastLoginAt)
		if since := now.Sub(last); err != nil || since < 0 || since >= loginRepeatAge {
			if t, err = saveLogin(d, t.ID, now.UTC().Format(time.RFC3339)); err != nil {
				trackerWriteError(d, w, found[0].ID, err)
				return
			}
		}
		jsonOK(w, map[string]any{"ok": true, "tracker_id": t.ID, "name": trackerLabel(d, t), "last_login_at": t.LastLoginAt})
	}
}

// trackersAt returns the shown trackers whose site a page's address belongs
// to: the same host, or failing that a subdomain of it (forum.tracker.example).
// An opted-out tracker's own pages belong to none, not to its parent site's.
func trackersAt(d *Deps, page string) []models.Tracker {
	host := normalizeHost(hostOfURL(strings.TrimSpace(page)))
	if host == "" {
		return nil
	}
	var same, under []models.Tracker
	for _, t := range d.Cfg.Trackers() {
		match := ""
		for _, site := range trackerSiteHosts(d, t.URL) {
			if host == site {
				match = "same"
				break
			}
			if hostMatches(host, site) {
				match = "under"
			}
		}
		switch match {
		case "same":
			same = append(same, t)
		case "under":
			under = append(under, t)
		}
	}
	found := same
	if len(same) == 0 {
		found = under
	}
	return slices.DeleteFunc(found, func(t models.Tracker) bool { return optedOut(d, t) })
}
