// summary.go — GET /api/summary: the read-only integration snapshot for
// homelab dashboards (Homepage, Homarr, scripts). Serves ONLY stored data —
// polling this endpoint never contacts a tracker; the background refresh loop
// keeps the numbers fresh. Mounted on the token-or-session group (server.go);
// full reference in docs/API.md.
package api

import (
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/stats"
	"github.com/Yata-Dash/Yata-Dash/internal/store"
	"github.com/Yata-Dash/Yata-Dash/internal/version"
)

// summaryTracker is one tracker's one-liner. Sizes come twice: the display
// string as the tracker reports it ("1.40 TiB") for direct templating, and a
// numeric GiB value for math/thresholds (same conversion as history charts).
type summaryTracker struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Abbr    string `json:"abbr,omitempty"`
	URL     string `json:"url"`
	Enabled bool   `json:"enabled"`
	// Status: ok | error | disabled | retired | no_api | unknown
	// ("unknown" = not refreshed since the server started; numbers below are
	// still the stored last-known values. "no_api" = scrape-only, manual or untyped).
	Status    string `json:"status"`
	ErrorKind string `json:"error_kind,omitempty"`

	Username   string     `json:"username,omitempty"`
	Group      string     `json:"group,omitempty"`
	GroupStyle *rankStyle `json:"group_style,omitempty"`

	Uploaded      string   `json:"uploaded,omitempty"`
	Downloaded    string   `json:"downloaded,omitempty"`
	Buffer        string   `json:"buffer,omitempty"`
	SeedSize      string   `json:"seed_size,omitempty"`
	UploadedGiB   *float64 `json:"uploaded_gib,omitempty"`
	DownloadedGiB *float64 `json:"downloaded_gib,omitempty"`
	BufferGiB     *float64 `json:"buffer_gib,omitempty"`
	SeedSizeGiB   *float64 `json:"seed_size_gib,omitempty"`
	Ratio         *float64 `json:"ratio,omitempty"`
	Seeding       *float64 `json:"seeding,omitempty"`
	Leeching      *float64 `json:"leeching,omitempty"`
	BonusPoints   *float64 `json:"bonus_points,omitempty"`
	HitAndRuns    *float64 `json:"hit_and_runs,omitempty"`
	Warnings      *float64 `json:"warnings,omitempty"`

	UnreadMail          bool `json:"unread_mail"`
	UnreadNotifications bool `json:"unread_notifications"`

	// UpdatedAt is when the totals above were read (MergedStats.ReadAt).
	UpdatedAt int64 `json:"updated_at"`
}

type summaryTotals struct {
	Trackers int `json:"trackers"`
	Enabled  int `json:"enabled"` // neither disabled nor shut down
	OK       int `json:"ok"`      // enabled trackers whose status is ok; no_api counts in neither this nor Issues
	Issues   int `json:"issues"`  // enabled trackers whose status is error
	NoAPI    int `json:"no_api"`  // enabled trackers whose status is no_api, so ok + no_api = enabled when all is well

	UploadedGiB   float64  `json:"uploaded_gib"`
	DownloadedGiB float64  `json:"downloaded_gib"`
	BufferGiB     float64  `json:"buffer_gib"`
	Ratio         *float64 `json:"ratio,omitempty"` // nil when nothing downloaded
}

// GET /api/summary
func getSummary(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		trackers := shownTrackers(d)
		totals := summaryTotals{Trackers: len(trackers)}
		out := make([]summaryTracker, 0, len(trackers))
		checks := checksForStatus(d)

		for _, t := range trackers {
			st := summaryTracker{
				ID: t.ID, Name: t.Name, URL: t.URL, Enabled: t.Enabled,
				Username: t.Username,
			}
			td, ok := d.Reg.TrackerByURL(t.URL)
			if ok {
				st.Abbr = td.Abbr
				if st.Name == "" {
					st.Name = td.Name
				}
			}

			merged, err := d.Stats.Merged(t.ID)
			if err == nil {
				nums := stats.NumericSnapshot(merged)
				str := func(field string) string {
					if f, ok := merged[field]; ok {
						if s, ok := f.Value.(string); ok {
							return s
						}
						return fmt.Sprintf("%v", f.Value)
					}
					return ""
				}
				num := func(field string) *float64 { return numberOf(nums, field) }
				st.Group = str("group")
				st.GroupStyle = rankStyleOf(groupsFor(d, td, t.ID), st.Group)
				if st.Username == "" {
					st.Username = str("username")
				}
				st.Uploaded, st.UploadedGiB = str("uploaded"), num("uploaded")
				st.Downloaded, st.DownloadedGiB = str("downloaded"), num("downloaded")
				st.Buffer, st.BufferGiB = str("buffer"), num("buffer")
				st.SeedSize, st.SeedSizeGiB = str("seed_size"), num("seed_size")
				st.Ratio = num("ratio")
				st.Seeding = num("seeding")
				st.Leeching = num("leeching")
				st.BonusPoints = num("bonus_points")
				st.HitAndRuns = num("hit_and_runs")
				st.Warnings = summaryCount(merged, "warnings")
				st.UnreadMail = str("unread_mail") == "true"
				st.UnreadNotifications = str("unread_notifications") == "true"
				st.UpdatedAt = merged.ReadAt()
			}

			st.Status, st.ErrorKind = trackerStatus(d, t, checks[t.ID])
			out = append(out, st)

			// The totals are the dashboard's: what a disabled tracker or one that
			// has shut down last had is in its own entry only.
			if !inUse(d, t) {
				continue
			}
			totals.Enabled++
			switch st.Status {
			case "ok":
				totals.OK++
			case "error":
				totals.Issues++
			case "no_api":
				totals.NoAPI++
			}
			if st.UploadedGiB != nil {
				totals.UploadedGiB += *st.UploadedGiB
			}
			if st.DownloadedGiB != nil {
				totals.DownloadedGiB += *st.DownloadedGiB
			}
			if st.BufferGiB != nil {
				totals.BufferGiB += *st.BufferGiB
			}
		}

		if totals.DownloadedGiB > 0 {
			r := totals.UploadedGiB / totals.DownloadedGiB
			totals.Ratio = &r
		}

		jsonOK(w, map[string]any{
			"version":      version.Version,
			"generated_at": time.Now().Unix(),
			"totals":       totals,
			"trackers":     out,
		})
	}
}

// summaryCount reads a count from the merged view for a non-history field,
// which NumericSnapshot never carries. Unparseable or non-finite values are
// "not reported" (nil), not zero.
func summaryCount(merged models.MergedStats, field string) *float64 {
	f, ok := merged[field]
	if !ok {
		return nil
	}
	var n float64
	switch v := f.Value.(type) {
	case float64:
		n = v
	case int:
		n = float64(v)
	case string:
		p, err := strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(v), ",", ""), 64)
		if err != nil {
			return nil
		}
		n = p
	default:
		return nil
	}
	if math.IsInf(n, 0) || math.IsNaN(n) {
		return nil
	}
	return &n
}

// trackerStatus derives the health one-liner from the tracker's last API
// contact, as GET /api/stats does; checks are its stored outcomes.
func trackerStatus(d *Deps, t models.Tracker, checks map[string]store.Check) (status, errKind string) {
	if !t.Enabled {
		return "disabled", ""
	}
	if _, retired := d.Reg.Retired(t.URL); retired {
		return "retired", ""
	}
	// Scrape-only and manual trackers have no API for this status to report
	// on. Without this they read "unknown" forever: never fetched, so never
	// seen. Scrape health is deliberately not folded in; it has its own
	// surface, and this field stays about the API.
	if d.Reg.APIKind(t.URL, t.Type) == "none" {
		return "no_api", ""
	}
	_, kind, tried := lastAPIOutcome(checks)
	switch {
	case !tried:
		return "unknown", ""
	case kind != "":
		return "error", kind
	}
	return "ok", ""
}

// checksForStatus is every tracker's stored outcomes, for trackerStatus. When
// they can't be read, a tracker reads "unknown" and its numbers still go out.
func checksForStatus(d *Deps) map[string]map[string]store.Check {
	checks, err := d.DB.Checks()
	if err != nil {
		d.logErrorf("summary: could not read the last refresh outcomes: %v", err)
	}
	return checks
}
