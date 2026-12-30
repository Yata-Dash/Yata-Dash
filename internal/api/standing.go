// standing.go — GET /api/standing: where the account stands on each tracker,
// for apps that decide what to download, keep or seed. The numbers of the
// summary, plus what they are measured against: the held rank with its perks,
// the tracker's own rules, and the goal (goal.go). Facts only: what makes a
// good download is the app's to say. Stored data, like the summary; full
// reference in docs/API.md.
package api

import (
	"net/http"
	"strings"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/defs"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/stats"
	"github.com/Yata-Dash/Yata-Dash/internal/store"
)

// standingTracker is one tracker's entry. What Yata doesn't know is left out,
// never sent as 0 or false: a missing perk or rule means "not recorded". Only a
// goal's requirement is there without its number, as it still applies.
type standingTracker struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Abbr string `json:"abbr,omitempty"`
	// Hosts is every domain the tracker is known by, for matching a search
	// result, an indexer or a torrent to it (see trackerSiteHosts).
	Hosts []string `json:"hosts"`
	// Status and ErrorKind are the summary's (trackerStatus).
	Status    string `json:"status"`
	ErrorKind string `json:"error_kind,omitempty"`
	// UpdatedAt is when the totals below were read (MergedStats.ReadAt).
	UpdatedAt int64 `json:"updated_at"`

	UploadedGiB       *float64 `json:"uploaded_gib,omitempty"`
	DownloadedGiB     *float64 `json:"downloaded_gib,omitempty"`
	Ratio             *float64 `json:"ratio,omitempty"`
	BufferGiB         *float64 `json:"buffer_gib,omitempty"`
	SeedSizeGiB       *float64 `json:"seed_size_gib,omitempty"`
	UploadedGiBPerDay *float64 `json:"uploaded_gib_per_day,omitempty"`

	Rank  *standingRank  `json:"rank,omitempty"`
	Rules *standingRules `json:"rules,omitempty"`
	Goal  *standingGoal  `json:"goal,omitempty"`
}

// standingRank is the rank the account holds.
type standingRank struct {
	Name string `json:"name"`
	// MinRatio is what the rank itself asks for. Falling under it isn't always
	// a demotion: some trackers never take a rank back.
	MinRatio float64        `json:"min_ratio,omitempty"`
	Perks    *standingPerks `json:"perks,omitempty"`
	Style    *rankStyle     `json:"style,omitempty"`
}

// rankStyle is how the tracker shows a rank, for an app that wants to show it
// the same way.
type rankStyle struct {
	Color   string `json:"color,omitempty"`   // CSS
	Icon    string `json:"icon,omitempty"`    // Font Awesome classes
	Sparkle bool   `json:"sparkle,omitempty"` // it glitters on the tracker's site
}

// standingPerks is what the rank gives, by the kinds a def's perks can have.
type standingPerks struct {
	Freeleech        float64 `json:"freeleech,omitempty"`         // percent of a download not counted
	UploadMultiplier float64 `json:"upload_multiplier,omitempty"` // 2 = double
	HnRImmune        bool    `json:"hnr_immune,omitempty"`        // no automatic warnings
}

// standingRules is the part of defs.TrackerRules an app can act on, under the
// same names. Listed one by one, so a field added to the defs doesn't become
// part of this API by accident.
type standingRules struct {
	// MinRatio is the one the tracker reports for this account where it does,
	// else the def's (requiredRatio).
	MinRatio            float64 `json:"min_ratio,omitempty"`
	Ratioless           bool    `json:"ratioless,omitempty"`
	MinSeedDays         int     `json:"min_seed_days,omitempty"`
	MinSeedHours        int     `json:"min_seed_hours,omitempty"`
	MinSeedDaysEpisode  int     `json:"min_seed_days_episode,omitempty"`
	MinSeedDaysSeason   int     `json:"min_seed_days_season,omitempty"`
	MinSeedHoursPerGiB  float64 `json:"min_seed_hours_per_gib,omitempty"`
	MinSeedHoursOverGiB float64 `json:"min_seed_hours_over_gib,omitempty"`
	MaxSeedDays         int     `json:"max_seed_days,omitempty"`
	SeedExemptRatio     float64 `json:"seed_exempt_ratio,omitempty"`
}

// GET /api/standing
func getStanding(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		trackers := shownTrackers(d)
		out := make([]standingTracker, 0, len(trackers))
		checks := checksForStatus(d)
		for _, t := range trackers {
			out = append(out, standingFor(d, t, checks[t.ID]))
		}
		jsonOK(w, map[string]any{
			"generated_at": time.Now().Unix(),
			"trackers":     out,
		})
	}
}

func standingFor(d *Deps, t models.Tracker, checks map[string]store.Check) standingTracker {
	st := standingTracker{ID: t.ID, Name: t.Name, Hosts: trackerSiteHosts(d, t.URL)}
	if st.Hosts == nil {
		st.Hosts = []string{}
	}
	st.Status, st.ErrorKind = trackerStatus(d, t, checks)
	td, _ := d.Reg.TrackerByURL(t.URL)
	st.Abbr = td.Abbr
	if st.Name == "" {
		st.Name = td.Name
	}

	merged, err := d.Stats.Merged(t.ID)
	if err != nil {
		merged = nil // the rules below still stand
	}
	nums := stats.NumericSnapshot(merged)
	st.UpdatedAt = merged.ReadAt()
	st.UploadedGiB = numberOf(nums, "uploaded")
	st.DownloadedGiB = numberOf(nums, "downloaded")
	st.Ratio = numberOf(nums, "ratio")
	st.BufferGiB = numberOf(nums, "buffer")
	st.SeedSizeGiB = numberOf(nums, "seed_size")
	st.UploadedGiBPerDay = numberOf(d.Stats.GrowthRates(t.ID), "uploaded")
	ladder := groupsFor(d, td, t.ID)
	st.Rank = heldRank(mergedFieldString(merged, "group"), ladder)
	st.Rules = standingRulesFor(td.Rules, requiredRatio(d, t, merged))
	if st.Goal = standingGoalFor(t, merged, ladder); st.Goal != nil {
		st.Goal.Style = rankStyleOf(ladder, st.Goal.Rank)
	}
	return st
}

// numberOf is a map's number for a field, nil when it has none.
func numberOf(nums map[string]float64, field string) *float64 {
	if v, ok := nums[field]; ok {
		return &v
	}
	return nil
}

// heldRank describes the rank an account holds; nil when none is known. A rank
// the ladder doesn't list still has its name.
func heldRank(name string, ladder []defs.GroupDef) *standingRank {
	if name == "" {
		return nil
	}
	rank := &standingRank{Name: name}
	i := defs.LadderIndex(ladder, name)
	if i < 0 {
		return rank
	}
	rank.MinRatio = ladder[i].Requirements.MinRatio
	rank.Style = rankStyleOf(ladder, name)
	var perks standingPerks
	for _, p := range ladder[i].Perks {
		if !p.HasFact() {
			continue
		}
		switch p.Kind {
		case defs.PerkFreeleech:
			perks.Freeleech = max(perks.Freeleech, p.Value)
		case defs.PerkUploadMultiplier:
			perks.UploadMultiplier = max(perks.UploadMultiplier, p.Value)
		case defs.PerkHnRImmune:
			perks.HnRImmune = true
		}
	}
	if perks != (standingPerks{}) {
		rank.Perks = &perks
	}
	return rank
}

// rankStyleOf is the look of a rank, nil when none is known.
func rankStyleOf(ladder []defs.GroupDef, name string) *rankStyle {
	i := defs.LadderIndex(ladder, name)
	if i < 0 {
		return nil
	}
	s := ladder[i].Style
	out := rankStyle{Color: defs.SafeColor(s.Color), Icon: defs.SafeIconClass(s.Icon), Sparkle: s.Sparkle}
	if strings.HasPrefix(out.Color, "var(") {
		out.Color = "" // one of Yata's own colours, which only its page has
	}
	if out == (rankStyle{}) {
		return nil
	}
	return &out
}

// standingRulesFor is nil when nothing is known of the tracker's rules.
func standingRulesFor(r *defs.TrackerRules, minRatio float64) *standingRules {
	out := standingRules{MinRatio: minRatio}
	if r != nil {
		// A tracker that reports a ratio to keep isn't ratioless, whatever its
		// def says: never both.
		out.Ratioless = r.Ratioless && minRatio == 0
		out.MinSeedDays = r.MinSeedDays
		out.MinSeedHours = r.MinSeedHours
		out.MinSeedDaysEpisode = r.MinSeedDaysEpisode
		out.MinSeedDaysSeason = r.MinSeedDaysSeason
		out.MinSeedHoursPerGiB = r.MinSeedHoursPerGiB
		out.MinSeedHoursOverGiB = r.MinSeedHoursOverGiB
		out.MaxSeedDays = r.MaxSeedDays
		out.SeedExemptRatio = r.SeedExemptRatio
	}
	if out == (standingRules{}) {
		return nil
	}
	return &out
}
