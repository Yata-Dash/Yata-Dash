package api

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/defs"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

// The cases the Detail page's coach is tested against too (nextRank.test.ts).
func TestNextRankAgreesWithTheCoach(t *testing.T) {
	raw, err := os.ReadFile("testdata/next_rank.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases struct {
		Ladder []defs.GroupDef
		Ahead  []struct {
			Held  string
			Ranks []string
		}
		Next []struct {
			Why           string
			JoinedDaysAgo int `json:"joined_days_ago"`
			Stats         map[string]string
			FromQui       []string `json:"from_qui"`
			Rank          string
			Met, Total    int
		}
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases.Ahead) == 0 || len(cases.Next) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range cases.Ahead {
		got := []string{}
		for _, g := range ranksAhead(cases.Ladder, c.Held) {
			got = append(got, g.Name)
		}
		if !reflect.DeepEqual(got, c.Ranks) {
			t.Errorf("ahead of %q: %v, want %v", c.Held, got, c.Ranks)
		}
	}
	for _, c := range cases.Next {
		merged := models.MergedStats{"join_date": {Value: time.Now().UTC().AddDate(0, 0, -c.JoinedDaysAgo).Format("2006-01-02")}}
		for field, v := range c.Stats {
			merged[field] = models.StatField{Value: v, Source: models.SourceAPI}
		}
		for _, field := range c.FromQui {
			merged[field] = models.StatField{Value: c.Stats[field], Source: models.SourceQUI}
		}
		goal := standingGoalFor(models.Tracker{}, merged, cases.Ladder)
		switch {
		case goal == nil && c.Rank != "":
			t.Errorf("%s: no goal, want %s", c.Why, c.Rank)
		case goal != nil && (goal.Source != "next_rank" || goal.Rank != c.Rank || goal.Met != c.Met || goal.Total != c.Total):
			t.Errorf("%s: %s %s %d/%d, want %s %d/%d", c.Why, goal.Source, goal.Rank, goal.Met, goal.Total, c.Rank, c.Met, c.Total)
		}
	}
}

const orchardDef = `{"schema_version":1,"key":"orchard","name":"Orchard","type":"unit3d","url":"https://orchard.invalid","groups":[
	{"name":"Seedling","style":{},"requirements":{}},
	{"name":"Sapling","style":{},"requirements":{"min_ratio":1}},
	{"name":"Oak","style":{"color":"red","icon":"fas fa-tree"},"requirements":{"min_ratio":1,"min_age":"365D","min_seedtime":"30D","min_real_uploaded":"5 TiB",
		"min_counts":[{"field":"snatched","count":50,"label":"Snatches"},{"field":"tree_percent","count":80}],
		"any_of":[{"min_uploaded":"25 TiB"},{"min_seed_size":"4 TiB","min_uploads":5}]}},
	{"name":"Gardener","style":{},"requirements":{"description":"Given by staff"},"track":"Staff"}]}`

// A part of an alternative that can't be read isn't met, and neither is the
// alternative, whatever its other parts say.
func TestGoalUnreadablePartIsNotMet(t *testing.T) {
	ladder := []defs.GroupDef{{Name: "Oak", Requirements: defs.GroupRequirements{
		AnyOf: []defs.GroupRequirements{{MinRatio: 1, MinUploaded: "plenty"}},
	}}}
	goal := standingGoalFor(models.Tracker{}, models.MergedStats{"ratio": {Value: "2.00"}, "uploaded": {Value: "9.00 TiB"}}, ladder)
	if goal == nil || goal.Met != 0 || goal.Total != 1 {
		t.Errorf("goal = %+v, want Oak with 0 of 1 met", goal)
	}
}

// goalsOf returns each tracker's goal as an app gets it.
func goalsOf(t *testing.T, d *Deps) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	for id, tr := range standingOf(t, d) {
		out[id], _ = tr["goal"].(map[string]any)
	}
	return out
}

// Every number of a goal, in its unit, with the fields named as in the history
// endpoint. Half of an alternative isn't enough.
func TestStandingGoalShape(t *testing.T) {
	d := standingDeps(t, orchardDef)
	addStanding(t, d, "a", "https://orchard.invalid", true, map[string]any{
		"group": "Sapling", "ratio": 1.25, "uploaded": "10.00 TiB", "seed_size": "3000 GiB", "uploads_approved": 7, "real_uploaded": "6.00 TiB",
		"join_date": time.Now().UTC().AddDate(0, 0, -400).Format("2006-01-02"), "snatched": "1,049", "tree_percent": 61.5,
	})
	req := func(field, label, unit string, current any, target float64, met bool) any {
		return map[string]any{"field": field, "label": label, "unit": unit, "current": current, "target": target, "met": met}
	}
	want := map[string]any{
		"rank": "Oak", "source": "next_rank", "met": 4.0, "total": 7.0,
		"style": map[string]any{"color": "red", "icon": "fas fa-tree"},
		"requirements": []any{
			req("ratio", "Ratio", "ratio", 1.25, 1, true),
			req("account_age", "Account Age", "days", 400.0, 365, true),
			req("avg_seed_time", "Avg Seed Time", "seconds", nil, 2592000, false),
			req("real_uploaded", "Real Uploaded", "GiB", 6144.0, 5120, true),
			req("snatched", "Snatches", "count", 1049.0, 50, true),
			req("tree_percent", "Tree Percent", "percent", 61.5, 80, false),
		},
		"any_of": []any{
			[]any{req("uploaded", "Uploaded", "GiB", 10240.0, 25600, false)},
			[]any{req("seed_size", "Seed Size", "GiB", 3000.0, 4096, false), req("uploads_approved", "Total Uploads", "count", 7.0, 5, true)},
		},
	}
	if got := any(goalsOf(t, d)["a"]); !reflect.DeepEqual(got, want) {
		g, _ := json.MarshalIndent(got, "", " ")
		w, _ := json.MarshalIndent(want, "", " ")
		t.Errorf("goal:\n got %s\nwant %s", g, w)
	}
}

// What the user chose comes first; a rank is only suggested when they chose
// nothing.
func TestStandingGoalSource(t *testing.T) {
	d := standingDeps(t, orchardDef)
	add := func(id string, tr models.Tracker, fields map[string]any) {
		t.Helper()
		tr.ID, tr.Name, tr.URL, tr.Type, tr.Enabled = id, id, "https://orchard.invalid", "unit3d", true
		if err := d.Cfg.AddTracker(tr); err != nil {
			t.Fatal(err)
		}
		if fields != nil {
			if err := d.Stats.SaveAPI(id, fields); err != nil {
				t.Fatal(err)
			}
		}
	}
	held := map[string]any{"group": "Seedling", "ratio": 0.5, "uploaded": "1.00 TiB"}
	add("rank", models.Tracker{TargetGroup: "Oak"}, held)
	add("typed", models.Tracker{Targets: map[string]string{"uploaded": "2 TiB", "fl_tokens": "3"}}, held)
	add("none", models.Tracker{}, held)
	add("given", models.Tracker{TargetGroup: "Gardener"}, held)
	add("gone", models.Tracker{TargetGroup: "Willow", Targets: map[string]string{"ratio": "0.4"}}, held)
	add("endless", models.Tracker{Targets: map[string]string{"ratio": "2"}}, map[string]any{"ratio": "Infinity"})
	add("unread", models.Tracker{}, nil)
	add("unreadtyped", models.Tracker{Targets: map[string]string{"uploaded": "2 TiB"}}, nil)

	got := goalsOf(t, d)
	for id, want := range map[string]struct {
		source, rank any
		met, total   float64
	}{
		"rank":        {"target_group", "Oak", 0, 7},
		"typed":       {"targets", nil, 0, 2},
		"none":        {"next_rank", "Sapling", 0, 1},
		"gone":        {"target_group", "Willow", 1, 1},
		"endless":     {"targets", nil, 1, 1},
		"unreadtyped": {"targets", nil, 0, 1},
	} {
		g := got[id]
		if g == nil || g["source"] != want.source || g["rank"] != want.rank || g["met"] != want.met || g["total"] != want.total {
			t.Errorf("%s: goal = %v, want %v", id, g, want)
		}
	}
	for _, id := range []string{"given", "unread"} {
		if got[id] != nil {
			t.Errorf("%s: goal = %v, want none", id, got[id])
		}
	}
	if g := got["endless"]; g != nil {
		if r := g["requirements"].([]any)[0].(map[string]any); r["current"] != nil || r["met"] != true {
			t.Errorf("an endless ratio: %v, want met without a number", r)
		}
	}

	// A chosen goal is counted as the highlights count it.
	var hl struct {
		Targets []struct {
			ID         string `json:"tracker_id"`
			Met, Total float64
		}
	}
	if err := json.Unmarshal([]byte(getJSON(t, d, "/api/highlights?limit=50")), &hl); err != nil {
		t.Fatal(err)
	}
	if len(hl.Targets) < 4 {
		t.Fatalf("highlights has %d targets", len(hl.Targets))
	}
	for _, h := range hl.Targets {
		if g := got[h.ID]; g == nil || g["met"] != h.Met || g["total"] != h.Total {
			t.Errorf("%s: goal %v, highlights %v/%v", h.ID, g, h.Met, h.Total)
		}
	}
	if body := getJSON(t, d, "/api/standing"); strings.Contains(body, `"requirements":null`) {
		t.Error("requirements is null, want a list")
	}
}
