// targeteval.go computes target-row met/unmet state for the alert engine's
// target_met event tracking. Mirrors web/src/views/grid.ts's targetRowsFor +
// the any_of/min_counts rendering in buildTargets, and web/src/utils/group.ts's
// groupRequirementsToTargets — parity of MEANING (what counts as "met"), not
// pixels. Kept separate from grid.ts's actual progress-bar math (percentages,
// ETAs) since events only need a boolean per row.
package api

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/defs"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/notify"
	"github.com/Yata-Dash/Yata-Dash/internal/parse"
	"github.com/Yata-Dash/Yata-Dash/internal/pathways"
)

// knownTargetLabels gives the display label for each core target key —
// mirrors CORE_TARGET_SPECS / targetRowsFor's row labels in the frontend.
var knownTargetLabels = map[string]string{
	"uploaded":       "Uploaded",
	"downloaded":     "Downloaded",
	"total_transfer": "Total Transfer",
	"ratio":          "Ratio",
	"seed_size":      "Seed Size",
	"total_uploads":  "Total Uploads",
	"days":           "Account Age",
	"avg_seed":       "Avg Seed Time",
	"total_seedtime": "Total Seed Time",
	"bonus_points":   "Bonus Points",
	"adoptions":      "Adoptions",
	"snatched":       "Snatched",
}

// targetKeyOrder is the fixed evaluation/label order for known target keys —
// mirrors the sequence of if-blocks in grid.ts's targetRowsFor — so any_of
// alternative labels and row iteration are deterministic instead of riding on
// Go's randomised map order.
var targetKeyOrder = []string{
	"uploaded", "downloaded", "total_transfer", "ratio", "seed_size", "total_uploads",
	"days", "avg_seed", "total_seedtime", "bonus_points", "adoptions", "snatched",
}

// evaluateTargetRows computes every EDGE-tracked target row for a tracker —
// base targets (t.Targets) plus its target group's min_counts and any_of
// alternatives — plus the logical met/total counts used in the target_met
// message's m/T. any_of alternatives collapse to ONE logical row for m/T
// (matching how buildTargets renders "One of" as a single requirement) but
// stay separate notify.TargetRow entries so each alternative can fire its
// own event when IT crosses (user-approved: two alternatives met at
// different times each fire, sharing the same m/T).
func evaluateTargetRows(t models.Tracker, merged models.MergedStats, groups []defs.GroupDef) (rows []notify.TargetRow, logicalMet, logicalTotal int) {
	targets := resolvedTargets(t, groups)
	for _, key := range sortedTargetKeys(targets) {
		tgt := targets[key]
		if tgt == "" {
			continue
		}
		met := baseTargetMet(key, tgt, merged)
		rows = append(rows, notify.TargetRow{Key: key, Label: targetLabel(key), Met: met})
		logicalTotal++
		if met {
			logicalMet++
		}
	}

	targetGroup := findGroupByName(groups, t.TargetGroup)
	if targetGroup == nil {
		return rows, logicalMet, logicalTotal
	}

	for _, mc := range targetGroup.Requirements.MinCounts {
		if mc.Field == "" || mc.Count <= 0 {
			continue
		}
		met := currentNumeric(merged, mc.Field) >= float64(mc.Count)
		rows = append(rows, notify.TargetRow{Key: "min_counts." + mc.Field, Label: countLabel(mc), Met: met})
		logicalTotal++
		if met {
			logicalMet++
		}
	}

	if anyOf := targetGroup.Requirements.AnyOf; len(anyOf) > 0 {
		logicalTotal++
		anyMet := false
		for i, alt := range anyOf {
			altTargets := groupRequirementsToTargets(alt)
			altKeys := sortedTargetKeys(altTargets)
			altMet := len(altKeys) > 0
			labels := make([]string, 0, len(altKeys))
			for _, k := range altKeys {
				if !baseTargetMet(k, altTargets[k], merged) {
					altMet = false
				}
				labels = append(labels, targetLabel(k))
			}
			rows = append(rows, notify.TargetRow{
				Key:   fmt.Sprintf("any_of.%d", i),
				Label: "One of: " + strings.Join(labels, " + "),
				Met:   altMet,
			})
			if altMet {
				anyMet = true
			}
		}
		if anyMet {
			logicalMet++
		}
	}
	return rows, logicalMet, logicalTotal
}

// resolvedTargets returns the targets t is measured against. Choosing a
// target group stores a copy of that group's base requirements (the UI never
// edits them one by one), so a definition that later adds or changes a
// requirement never reached the copy: a rank that gained a real-upload
// requirement still read as met. While the group exists, its current
// requirements are the targets. Manual targets, and a group the definition no
// longer has, keep the stored map.
func resolvedTargets(t models.Tracker, groups []defs.GroupDef) map[string]string {
	if g := findGroupByName(groups, t.TargetGroup); g != nil {
		return groupRequirementsToTargets(g.Requirements)
	}
	return t.Targets
}

// withResolvedTargets is resolvedTargets for callers holding only the tracker:
// a copy of t whose Targets come from its target group's current definition.
func withResolvedTargets(d *Deps, t models.Tracker) models.Tracker {
	if t.TargetGroup == "" || d.Reg == nil {
		return t
	}
	if td, ok := d.Reg.TrackerByURL(t.URL); ok {
		t.Targets = resolvedTargets(t, groupsFor(d, td, t.ID))
	}
	return t
}

// findGroupByName looks up a group def by name (case-insensitive), or nil.
func findGroupByName(groups []defs.GroupDef, name string) *defs.GroupDef {
	if name == "" {
		return nil
	}
	for i := range groups {
		if strings.EqualFold(groups[i].Name, name) {
			return &groups[i]
		}
	}
	return nil
}

// sortedTargetKeys returns a target map's keys in canonical order (known
// keys first, in targetKeyOrder, then any custom keys alphabetically) so
// evaluation and any_of labels are deterministic.
func sortedTargetKeys(targets map[string]string) []string {
	seen := make(map[string]bool, len(targets))
	out := make([]string, 0, len(targets))
	for _, k := range targetKeyOrder {
		if _, ok := targets[k]; ok {
			out = append(out, k)
			seen[k] = true
		}
	}
	var extra []string
	for k := range targets {
		if !seen[k] {
			extra = append(extra, k)
		}
	}
	sort.Strings(extra)
	return append(out, extra...)
}

// targetLabel is a known key's display label, or the title-cased key itself.
func targetLabel(key string) string {
	if l, ok := knownTargetLabels[key]; ok {
		return l
	}
	return titleCaseKey(key)
}

// countLabel is a min_counts entry's display label.
func countLabel(mc defs.MinCountReq) string {
	if mc.Label != "" {
		return mc.Label
	}
	return titleCaseKey(mc.Field)
}

// titleCaseKey mirrors web/src/utils/format.ts's fieldLabel: "fl_tokens" →
// "Fl Tokens".
func titleCaseKey(key string) string {
	parts := strings.Split(key, "_")
	for i, p := range parts {
		if p == "" {
			continue
		}
		parts[i] = strings.ToUpper(p[:1]) + p[1:]
	}
	return strings.Join(parts, " ")
}

// targetStat is the merged stat a target key is measured against. Unknown and
// custom keys target the stat of the same name.
func targetStat(key string) string {
	switch key {
	case "total_uploads":
		return "uploads_approved"
	case "days":
		return "join_date"
	case "avg_seed":
		return "avg_seed_time"
	}
	return key
}

// measureTarget reads both sides of one base target as numbers of the same
// unit: GiB for sizes, seconds for seed times, days for account age. Current is
// nil when the tracker doesn't report the stat, and target when it isn't a
// number above 0.
func measureTarget(key, tgt string, merged models.MergedStats) (current, target *float64) {
	cur := mergedFieldString(merged, targetStat(key))
	switch key {
	case "uploaded", "downloaded", "total_transfer", "seed_size":
		current, target = parse.SizeToGiB(cur), parse.SizeToGiB(tgt)
	case "ratio":
		current, target = numberIn(cur, parseRatioValue), numberIn(tgt, parseRatioValue)
	case "days":
		current, target = numberIn(cur, daysSince), numberIn(tgt, pathways.ParseDurationDays)
	case "avg_seed", "total_seedtime":
		current, target = parse.SeedTimeToSeconds(cur), parse.SeedTimeToSeconds(tgt)
	case "total_uploads", "bonus_points", "adoptions", "snatched":
		current, target = numberIn(cur, parseCleanFloat), numberIn(tgt, parseCleanFloat)
	default:
		// A size when the target is one, else a plain number: a stat of the
		// other shape can't be compared, so it reads as not reported (mirrors
		// grid.ts's generic fallback loop).
		if target = parse.SizeToGiB(tgt); target != nil {
			current = parse.SizeToGiB(cur)
		} else {
			current, target = numberIn(cur, parseCleanFloat), numberIn(tgt, parseCleanFloat)
		}
	}
	if target != nil && (*target <= 0 || math.IsNaN(*target)) {
		target = nil
	}
	return current, target
}

// baseTargetMet reports whether one base/alt target key is currently met.
// Missing or unparseable current data is UNMET, never skipped — an omitted
// stat may be an omitted zero (mirrors grid.ts's "miss" fallback rows). An
// estimate reads high, so it never meets a target.
func baseTargetMet(key, tgt string, merged models.MergedStats) bool {
	current, target := measureTarget(key, tgt, merged)
	return current != nil && target != nil && *current >= *target && !merged.Estimated(targetStat(key))
}

// numberIn is what read makes of raw, nil when it can't.
func numberIn(raw string, read func(string) (float64, bool)) *float64 {
	if v, ok := read(raw); ok {
		return &v
	}
	return nil
}

// parseRatioValue parses a ratio field that may be numeric or an "infinite"
// sentinel (some trackers/normalizeCustomString report "Infinity"/"∞"/"Inf"
// when downloaded is 0) — mirrors web/src/utils/format.ts's parseRatio.
func parseRatioValue(raw string) (float64, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	if strings.EqualFold(s, "infinity") || strings.EqualFold(s, "inf") || s == "∞" {
		return math.Inf(1), true
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

// daysSince is the whole days since a date (YYYY-MM-DD, a full timestamp is
// tolerated as in the rest of the app).
func daysSince(date string) (float64, bool) {
	date = strings.TrimSpace(date)
	if len(date) > 10 {
		date = date[:10]
	}
	parsed, err := time.Parse("2006-01-02", date)
	if err != nil {
		return 0, false
	}
	return math.Floor(time.Since(parsed).Hours() / 24), true
}

func parseCleanFloat(raw string) (float64, bool) {
	s := strings.ReplaceAll(strings.TrimSpace(raw), ",", "")
	if s == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

// currentNumeric reads a merged stat field as a plain number, treating
// anything missing/unparseable as 0 — an omitted count is an omitted zero,
// never a skip (same rule as baseTargetMet).
func currentNumeric(merged models.MergedStats, field string) float64 {
	v, _ := parseCleanFloat(mergedFieldString(merged, field))
	return v
}

// groupAgeDays reads a group's min_age as whole days, rounded up, with the
// page's 30-day months. The page shows no row for a days target that isn't a
// whole number, and ParseDurationDays' 30.44-day months made one of every
// "6M"; it still reads a bare day count. Not ageDays, where "6m" can only mean
// months: a tracker's own ladder can end in minutes ("1D 30m").
func groupAgeDays(minAge string) (int, bool) {
	if norm, ok := parse.NormalizeDurationInput(minAge); ok {
		if secs := parse.SeedTimeToSeconds(norm); secs != nil && *secs >= 86400 {
			return int(math.Ceil(*secs / 86400)), true
		}
	}
	days, ok := pathways.ParseDurationDays(minAge)
	return int(math.Ceil(days)), ok
}

// groupRequirementsToTargets ports web/src/utils/group.ts's function of the
// same name: maps a group requirement set's BASE fields (never any_of —
// callers handle alternatives separately) to the same target-map keys the
// settings form uses. min_age and the seed times normalise to plain days/seconds
// like the frontend's "Load from Group" does. A Description is never
// evaluated (the group isn't stat-based), as in the frontend.
func groupRequirementsToTargets(req defs.GroupRequirements) map[string]string {
	out := map[string]string{}
	if req.MinUploaded != "" {
		out["uploaded"] = req.MinUploaded
	}
	// real_uploaded is not a core key: like a manual target on it, it goes
	// through baseTargetMet's default branch, which compares sizes.
	if req.MinRealUploaded != "" {
		out["real_uploaded"] = req.MinRealUploaded
	}
	if req.MinDownloaded != "" {
		out["downloaded"] = req.MinDownloaded
	}
	if req.MinTotalTransfer != "" {
		out["total_transfer"] = req.MinTotalTransfer
	}
	if req.MinRatio != 0 {
		out["ratio"] = strconv.FormatFloat(req.MinRatio, 'f', -1, 64)
	}
	if req.MinSeedSize != "" {
		out["seed_size"] = req.MinSeedSize
	}
	if req.MinUploads != 0 {
		out["total_uploads"] = strconv.Itoa(req.MinUploads)
	}
	if req.MinAdoptions != 0 {
		out["adoptions"] = strconv.Itoa(req.MinAdoptions)
	}
	if days, ok := groupAgeDays(req.MinAge); ok {
		out["days"] = strconv.Itoa(days)
	}
	if sec := parse.SeedTimeToSeconds(req.MinSeedtime); sec != nil {
		out["avg_seed"] = strconv.FormatFloat(*sec, 'f', -1, 64)
	}
	if sec := parse.SeedTimeToSeconds(req.MinTotalSeedtime); sec != nil {
		out["total_seedtime"] = strconv.FormatFloat(*sec, 'f', -1, 64)
	}
	if req.MinBonusPoints != 0 {
		out["bonus_points"] = strconv.Itoa(req.MinBonusPoints)
	}
	// monthly_uploads falls through baseTargetMet's default branch, which
	// compares the merged stat of the same name — so it evaluates properly on
	// a tracker that reports it, and stays unmet (customMet on a missing
	// field) on one that doesn't, matching the dashboard's eligibility math
	// where an unavailable stat is assumed zero.
	if req.MinMonthlyUploads != 0 {
		out["monthly_uploads"] = strconv.Itoa(req.MinMonthlyUploads)
	}
	return out
}
