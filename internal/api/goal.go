// goal.go — the goal of a GET /api/standing entry: the targets the user chose
// for a tracker, or else the next rank, with the numbers behind each
// requirement. Which rank is next mirrors web/src/views/coach.ts, so an app
// and the Detail page name the same one: both are tested against
// testdata/next_rank.json.
package api

import (
	"math"
	"strings"

	"github.com/Yata-Dash/Yata-Dash/internal/defs"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/parse"
)

// Where a goal comes from (standingGoal.Source).
const (
	goalTargetGroup = "target_group" // the rank the user chose
	goalTargets     = "targets"      // targets the user typed in
	goalNextRank    = "next_rank"    // nothing chosen: the next rank up
)

type standingGoal struct {
	Rank   string `json:"rank,omitempty"` // none for typed-in targets
	Source string `json:"source"`
	// Style is that rank's look.
	Style *rankStyle `json:"style,omitempty"`
	// Met and Total count as /api/highlights does: AnyOf is one requirement.
	Met          int               `json:"met"`
	Total        int               `json:"total"`
	Requirements []goalRequirement `json:"requirements"`
	// AnyOf is needed too: every requirement of any one of its lists.
	AnyOf [][]goalRequirement `json:"any_of,omitempty"`
}

type goalRequirement struct {
	Field string `json:"field"`
	Label string `json:"label"`
	Unit  string `json:"unit"`
	// Current is null when it can't be put as a number: the tracker doesn't
	// report it, or a ratio with nothing downloaded.
	Current *float64 `json:"current"`
	Target  float64  `json:"target"`
	Met     bool     `json:"met"`
}

// standingGoalFor is what the account works toward on a tracker, nil when
// nothing was chosen and no rank is left to reach.
func standingGoalFor(t models.Tracker, merged models.MergedStats, ladder []defs.GroupDef) *standingGoal {
	chosen := standingGoal{Rank: t.TargetGroup, Source: goalTargetGroup}
	if t.TargetGroup == "" {
		chosen.Source = goalTargets
	}
	var req defs.GroupRequirements
	if g := findGroupByName(ladder, t.TargetGroup); g != nil {
		req = g.Requirements
	}
	chosen.measure(resolvedTargets(t, ladder), req, merged)
	if chosen.Total > 0 {
		return &chosen
	}
	// A chosen rank with nothing to measure (one staff give) stays the user's
	// choice, so no other rank is named in its place. Without any stats there
	// is nothing to tell the next rank by.
	if t.TargetGroup != "" || len(merged) == 0 {
		return nil
	}
	for _, g := range ranksAhead(ladder, mergedFieldString(merged, "group")) {
		next := standingGoal{Rank: g.Name, Source: goalNextRank}
		next.measure(groupRequirementsToTargets(g.Requirements), g.Requirements, merged)
		if next.Met < next.Total {
			return &next
		}
	}
	return nil
}

// measure fills in the requirements: targets, then what a targets map can't
// hold, req's counts and alternatives. Counted as evaluateTargetRows does, so
// one whose target can't be read is in the total though it can't be listed.
func (goal *standingGoal) measure(targets map[string]string, req defs.GroupRequirements, merged models.MergedStats) {
	add := func(met bool) {
		goal.Total++
		if met {
			goal.Met++
		}
	}
	for _, key := range sortedTargetKeys(targets) {
		if targets[key] != "" {
			add(baseTargetMet(key, targets[key], merged))
		}
	}
	goal.Requirements = goalRequirements(targets, merged)
	for _, mc := range req.MinCounts {
		if mc.Field == "" || mc.Count <= 0 {
			continue
		}
		r := goalRequirement{Field: mc.Field, Label: countLabel(mc), Unit: goalUnit(mc.Field, ""), Target: float64(mc.Count)}
		r.Current = finite(numberIn(mergedFieldString(merged, mc.Field), parseCleanFloat))
		r.Met = r.Current != nil && *r.Current >= r.Target
		goal.Requirements = append(goal.Requirements, r)
		add(r.Met)
	}
	if len(req.AnyOf) == 0 {
		return
	}
	anyMet := false
	for _, alt := range req.AnyOf {
		targets := groupRequirementsToTargets(alt)
		if reqs := goalRequirements(targets, merged); len(reqs) > 0 {
			goal.AnyOf = append(goal.AnyOf, reqs)
		}
		met := len(targets) > 0
		for key, tgt := range targets {
			met = met && baseTargetMet(key, tgt, merged)
		}
		anyMet = anyMet || met
	}
	add(anyMet)
}

// goalRequirements measures each of a set of targets, in the order the
// dashboard shows them.
func goalRequirements(targets map[string]string, merged models.MergedStats) []goalRequirement {
	out := make([]goalRequirement, 0, len(targets))
	for _, key := range sortedTargetKeys(targets) {
		current, target := measureTarget(key, targets[key], merged)
		if finite(target) == nil {
			continue
		}
		field := targetStat(key)
		if key == "days" {
			field = "account_age" // measured in days, from join_date
		}
		out = append(out, goalRequirement{
			Field: field, Label: targetLabel(key), Unit: goalUnit(field, targets[key]),
			Current: finite(current), Target: *target, Met: baseTargetMet(key, targets[key], merged),
		})
	}
	return out
}

// goalUnit is a requirement's unit, in the words of /api/history/series.
func goalUnit(field, tgt string) string {
	switch {
	case field == "account_age":
		return "days"
	case strings.HasSuffix(field, "_percent"):
		return "percent"
	case parse.SizeToGiB(tgt) != nil:
		return "GiB"
	}
	return fieldUnit(field)
}

// finite is v, nil when JSON can't carry it: a ratio with nothing downloaded
// is endless.
func finite(v *float64) *float64 {
	if v == nil || math.IsInf(*v, 0) || math.IsNaN(*v) {
		return nil
	}
	return v
}

// canBeEarned reports whether a rank can be worked toward, rather than only
// being given.
func canBeEarned(g defs.GroupDef) bool {
	r := g.Requirements
	return len(groupRequirementsToTargets(r)) > 0 || len(r.AnyOf) > 0 || len(r.MinCounts) > 0
}

// ranksAhead lists the ranks to work toward from the one held: those after it
// on its track. From a rank the ladder doesn't know, the whole main ladder,
// and the same from a side-track rank with nothing to earn after it (one staff
// give): it says nothing about where the account stands on the main ladder.
func ranksAhead(ladder []defs.GroupDef, held string) []defs.GroupDef {
	at, track := defs.LadderIndex(ladder, held), ""
	if at >= 0 {
		track = ladder[at].Track
	}
	after := func(at int, track string) (out []defs.GroupDef) {
		for i, g := range ladder {
			if i > at && g.Track == track && canBeEarned(g) {
				out = append(out, g)
			}
		}
		return out
	}
	ahead := after(at, track)
	if len(ahead) == 0 && track != "" {
		return after(-1, "")
	}
	return ahead
}
