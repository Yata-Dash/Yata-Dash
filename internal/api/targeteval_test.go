package api

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/defs"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

func statField(v any) models.StatField { return models.StatField{Value: v} }

// TestEvaluateTargetRowsBaseTargets covers the base-target boundary rules:
// >= is met, a missing current stat is UNMET (never skipped), and ratio
// "Infinity" clears any finite target.
func TestEvaluateTargetRowsBaseTargets(t *testing.T) {
	joinDate := time.Now().AddDate(-1, -1, 0).Format("2006-01-02") // well over 30 days old
	tr := models.Tracker{
		ID: "t1",
		Targets: map[string]string{
			"uploaded":  "1 TiB",
			"ratio":     "2.0",
			"days":      "30",
			"fl_tokens": "10", // custom key — current stat never arrives below
		},
	}
	m := models.MergedStats{
		"uploaded":  statField("2 TiB"),    // met
		"ratio":     statField("Infinity"), // met — ∞ always clears a finite target
		"join_date": statField(joinDate),   // met — well past 30 days
		// fl_tokens absent entirely.
	}
	rows, met, total := evaluateTargetRows(tr, m, nil)
	if total != 4 {
		t.Fatalf("total = %d, want 4", total)
	}
	if met != 3 {
		t.Fatalf("met = %d, want 3 (fl_tokens must stay unmet)", met)
	}
	for _, r := range rows {
		switch r.Key {
		case "uploaded", "ratio", "days":
			if !r.Met {
				t.Errorf("%s: expected met", r.Key)
			}
		case "fl_tokens":
			if r.Met {
				t.Error("fl_tokens: a missing current stat must be UNMET, not skipped")
			}
		}
	}
}

// TestNumberStatsCount: a tracker that reports its stats as JSON numbers is
// measured like one that reports them as text.
func TestNumberStatsCount(t *testing.T) {
	groups := []defs.GroupDef{{Name: "Elite", Requirements: defs.GroupRequirements{
		MinRatio: 2, MinUploads: 5, MinBonusPoints: 1000, MinSeedtime: "10D",
		MinCounts: []defs.MinCountReq{{Field: "seeding", Count: 20}},
	}}}
	m := models.MergedStats{
		"ratio": statField(2.5), "uploads_approved": statField(5.0), "bonus_points": statField(5000000.0),
		"avg_seed_time": statField(864000.0), "seeding": statField(20.0),
	}
	if rows, met, total := evaluateTargetRows(models.Tracker{TargetGroup: "Elite"}, m, groups); met != 5 || total != 5 {
		t.Errorf("met %d of %d, want 5 of 5: %+v", met, total, rows)
	}
	m["seeding"] = statField(19.0)
	if _, met, _ := evaluateTargetRows(models.Tracker{TargetGroup: "Elite"}, m, groups); met != 4 {
		t.Errorf("met %d with one short, want 4", met)
	}

	p, ok := computeGoalPacing("bonus_points", "5000100", time.Now().AddDate(0, 0, 10).Format("2006-01-02"), m,
		map[string]float64{"bonus_points": 1}, time.Now())
	if !ok || p.State != PacingBehind {
		t.Errorf("goal pacing = %+v (ok %v), want behind", p, ok)
	}
	if got := statsFromMerged(m).Counts["seeding"]; got != 19 {
		t.Errorf("pathways seeding count = %v, want 19", got)
	}
	m["group"] = statField("Power User")
	if got := statsFromMerged(m).Group; got != "Power User" {
		t.Errorf("pathways rank = %q, want Power User", got)
	}
	if got := statsFromMerged(m).AvgSeedSec; got != 864000 {
		t.Errorf("pathways avg seed time = %v, want 864000", got)
	}
}

// An estimated average seed time reads high, so it never shows a rank as met.
func TestEstimatedSeedTimeMeetsNothing(t *testing.T) {
	groups := []defs.GroupDef{{Name: "Elite", Requirements: defs.GroupRequirements{MinSeedtime: "10D"}}}
	tr := models.Tracker{TargetGroup: "Elite"}
	for src, want := range map[models.Source]int{models.SourceAPI: 1, models.SourceManual: 1, models.SourceQUI: 0} {
		m := models.MergedStats{"avg_seed_time": {Value: 9e6, Source: src}}
		if _, met, total := evaluateTargetRows(tr, m, groups); met != want || total != 1 {
			t.Errorf("from %s: met %d of %d, want %d of 1", src, met, total, want)
		}
		if got := statsFromMerged(m).AvgSeedEstimated; got != (src == models.SourceQUI) {
			t.Errorf("from %s: pathways estimated = %v", src, got)
		}
	}
}

// TestEvaluateTargetRowsBoundariesAndCustomFallback checks the >= boundary at
// exact equality, GiB size parsing, and the unknown-key numeric fallback
// (mirrors grid.ts's generic loop: size parse first, then plain numbers).
func TestEvaluateTargetRowsBoundariesAndCustomFallback(t *testing.T) {
	tr := models.Tracker{
		ID: "t1",
		Targets: map[string]string{
			"seed_size":       "1 TiB", // current below in raw units, equal in GiB
			"ratio":           "2.0",
			"upload_snatches": "50", // unknown key, plain numeric fallback
		},
	}
	m := models.MergedStats{
		"seed_size":       statField("1024 GiB"), // exactly 1 TiB
		"ratio":           statField("1.99"),     // just under target
		"upload_snatches": statField("100"),
	}
	rows, met, total := evaluateTargetRows(tr, m, nil)
	if total != 3 || met != 2 {
		t.Fatalf("met/total = %d/%d, want 2/3", met, total)
	}
	for _, r := range rows {
		switch r.Key {
		case "seed_size":
			if !r.Met {
				t.Error("1024 GiB current vs 1 TiB target must be MET (>= at exact equality)")
			}
		case "ratio":
			if r.Met {
				t.Error("ratio 1.99 < target 2.0 must be UNMET")
			}
		case "upload_snatches":
			if !r.Met {
				t.Error("unknown key with numeric current/target must fall back to plain numeric compare")
			}
			if r.Label != "Upload Snatches" {
				t.Errorf("label = %q, want title-cased \"Upload Snatches\"", r.Label)
			}
		}
	}
}

// TestEvaluateTargetRowsEmpty: a tracker with no targets and no target group
// yields nothing to track — the caller (evaluateTrackerTargets) relies on
// this to skip calling into the alert engine at all.
func TestEvaluateTargetRowsEmpty(t *testing.T) {
	rows, met, total := evaluateTargetRows(models.Tracker{ID: "t1"}, models.MergedStats{}, nil)
	if len(rows) != 0 || met != 0 || total != 0 {
		t.Fatalf("expected an empty result, got rows=%d met=%d total=%d", len(rows), met, total)
	}
}

func TestEvaluateTargetRowsCombinedTransferRequirement(t *testing.T) {
	req := defs.GroupRequirements{MinTotalTransfer: "500 GB"}
	tr := models.Tracker{ID: "t1", TargetGroup: "Member", Targets: groupRequirementsToTargets(req)}
	groups := []defs.GroupDef{{Name: "Member", Requirements: req}}
	merged := models.MergedStats{"total_transfer": statField("600 GB")}
	rows, met, total := evaluateTargetRows(tr, merged, groups)
	if len(rows) != 1 || met != 1 || total != 1 {
		t.Fatalf("combined transfer rows=%+v met=%d total=%d", rows, met, total)
	}
	if rows[0].Key != "total_transfer" || rows[0].Label != "Total Transfer" || !rows[0].Met {
		t.Fatalf("combined transfer row = %+v", rows[0])
	}
}

// TestEvaluateTargetRowsMinCountsAndAnyOf covers a target group's min_counts
// (one EDGE row per count, label falls back to title-case) and any_of (one
// EDGE row PER ALTERNATIVE, but the two alternatives collapse to a single
// logical row for the m/T count).
func TestEvaluateTargetRowsMinCountsAndAnyOf(t *testing.T) {
	tr := models.Tracker{ID: "t1", TargetGroup: "Elite"}
	groups := []defs.GroupDef{
		{
			Name: "Elite",
			Requirements: defs.GroupRequirements{
				MinCounts: []defs.MinCountReq{
					{Field: "vanguard_seeds", Count: 5, Label: "Vanguard"},
					{Field: "champion_seeds", Count: 10}, // no label → title-cased field
				},
				AnyOf: []defs.GroupRequirements{
					{MinUploaded: "1 TiB"},
					{MinSeedSize: "500 GiB"},
				},
			},
		},
	}
	m := models.MergedStats{
		"vanguard_seeds": statField("5"),       // met (>= 5)
		"champion_seeds": statField("3"),       // unmet (< 10)
		"uploaded":       statField("2 TiB"),   // meets any_of alt 0
		"seed_size":      statField("100 GiB"), // does not meet any_of alt 1
	}
	rows, met, total := evaluateTargetRows(tr, m, groups)

	// Logical total: 2 min_counts rows + 1 (any_of collapses to ONE logical row).
	if total != 3 {
		t.Fatalf("logical total = %d, want 3", total)
	}
	// Logical met: vanguard (1) + any_of met via alt 0 (1) = 2; champion unmet.
	if met != 2 {
		t.Fatalf("logical met = %d, want 2", met)
	}
	// EDGE rows: 2 min_counts + 2 any_of alternatives = 4 separate rows.
	if len(rows) != 4 {
		t.Fatalf("edge rows = %d, want 4", len(rows))
	}

	found := map[string]bool{}
	for _, r := range rows {
		found[r.Key] = true
		switch r.Key {
		case "min_counts.vanguard_seeds":
			if !r.Met || r.Label != "Vanguard" {
				t.Errorf("vanguard_seeds row = %+v, want met=true label=Vanguard", r)
			}
		case "min_counts.champion_seeds":
			if r.Met || r.Label != "Champion Seeds" {
				t.Errorf("champion_seeds row = %+v, want met=false label=Champion Seeds", r)
			}
		case "any_of.0":
			if !r.Met {
				t.Errorf("any_of.0 (uploaded alt) row = %+v, want met=true", r)
			}
		case "any_of.1":
			if r.Met {
				t.Errorf("any_of.1 (seed_size alt) row = %+v, want met=false", r)
			}
		}
	}
	for _, k := range []string{"min_counts.vanguard_seeds", "min_counts.champion_seeds", "any_of.0", "any_of.1"} {
		if !found[k] {
			t.Errorf("expected row %q, not found", k)
		}
	}
}

// TestEvaluateTargetRowsRealUploadRequirement: a group needing both total and
// real upload yields two rows, and real upload compares as a size against the
// real_uploaded stat, independently of the total.
func TestEvaluateTargetRowsRealUploadRequirement(t *testing.T) {
	req := defs.GroupRequirements{MinUploaded: "5 TiB", MinRealUploaded: "1 TiB"}
	tr := models.Tracker{ID: "t1", TargetGroup: "Super", Targets: groupRequirementsToTargets(req)}
	groups := []defs.GroupDef{{Name: "Super", Requirements: req}}
	merged := models.MergedStats{"uploaded": statField("13.41 TiB"), "real_uploaded": statField("639.13 GiB")}
	rows, met, total := evaluateTargetRows(tr, merged, groups)
	if len(rows) != 2 || met != 1 || total != 2 {
		t.Fatalf("rows=%+v met=%d total=%d, want total met and real upload not", rows, met, total)
	}
	for _, r := range rows {
		switch r.Key {
		case "uploaded":
			if !r.Met {
				t.Errorf("uploaded row should be met: %+v", r)
			}
		case "real_uploaded":
			if r.Met || r.Label != "Real Uploaded" {
				t.Errorf("real upload row = %+v, want unmet and labelled Real Uploaded", r)
			}
		default:
			t.Errorf("unexpected row %+v", r)
		}
	}
}

// TestTotalSeedTimeRequirement: the seed time of every torrent together, apart
// from the average, from a tracker that sends either as seconds or as text.
func TestTotalSeedTimeRequirement(t *testing.T) {
	req := defs.GroupRequirements{MinSeedtime: "10D", MinTotalSeedtime: "500D"}
	groups := []defs.GroupDef{{Name: "Elite", Requirements: req}}
	tr := models.Tracker{TargetGroup: "Elite"}
	for _, tc := range []struct {
		total any
		met   bool
	}{{499.0 * 86400, false}, {500.0 * 86400, true}, {"1Y 4M 3W", true}, {"1Y 4M", false}, {nil, false}} {
		rows, _, _ := evaluateTargetRows(tr, models.MergedStats{"avg_seed_time": statField("5D"), "total_seedtime": statField(tc.total)}, groups)
		if len(rows) != 2 || rows[0].Met || rows[1].Label != "Total Seed Time" || rows[1].Met != tc.met {
			t.Errorf("total %v: rows = %+v, want total met %v and average unmet", tc.total, rows, tc.met)
		}
	}

	in := map[string]string{"total_seedtime": "500D"}
	got, err := sanitizeTargets(in)
	if err != nil || got["total_seedtime"] != "43200000" {
		t.Errorf("a typed target is stored as %q (%v), want seconds", got["total_seedtime"], err)
	}
	if _, err := sanitizeTargets(map[string]string{"total_seedtime": "a while"}); err == nil {
		t.Error("a target that is not a duration was stored")
	}
	p, ok := computeGoalPacing("total_seedtime", "43200000", time.Now().UTC().AddDate(0, 0, 10).Format("2006-01-02"),
		models.MergedStats{"total_seedtime": statField(400.0 * 86400)}, nil, time.Now())
	if !ok || p.Required != 10 {
		t.Errorf("goal pacing = %+v (ok %v), want 10 days' seeding a day", p, ok)
	}
	if got := statsFromMerged(models.MergedStats{"total_seedtime": statField(86400.0)}).TotalSeedSec; got != 86400 {
		t.Errorf("pathways total seed time = %v, want 86400", got)
	}
}

// TestGroupAgeTargetIsWholeDays: the page reads an age target as a whole
// number of days and shows no row for anything else, so a group's months must
// not come out as a fraction. Months are 30 days, as on the page.
func TestGroupAgeTargetIsWholeDays(t *testing.T) {
	for _, tc := range []struct{ minAge, want string }{
		{"1M", "30"}, {"6M", "180"}, {"12M", "360"}, {"1Y 3M", "455"},
		{"1Y", "365"}, {"2W", "14"}, {"90D", "90"}, {"1Y 5M 3W 4D", "540"},
		{"8 months", "240"}, {"45", "45"}, {"1.5M", "45"}, {"10.5", "11"}, {"1.5D", "2"},
		{"", ""}, {"a while", ""},
		// A tracker's own ladder gives seconds, so its ages can end in hours
		// and minutes: an "m" there is not months.
		{"1D 30m", "2"}, {"6M 2D 15h 21m 36s", "183"}, {"30m", ""},
	} {
		req := defs.GroupRequirements{MinAge: tc.minAge}
		tr := models.Tracker{ID: "t1", TargetGroup: "Member"}
		got := resolvedTargets(tr, []defs.GroupDef{{Name: "Member", Requirements: req}})["days"]
		if got != tc.want {
			t.Errorf("min_age %q: days target %q, want %q", tc.minAge, got, tc.want)
		}
	}
}

// TestGroupTargetsFollowTheCurrentDefinition: targets loaded from a group are
// a copy taken when the group was chosen. A definition that later adds a
// requirement (here real upload) must be measured at once, without the user
// choosing the group again; manual targets and a vanished group keep what was
// stored.
func TestGroupTargetsFollowTheCurrentDefinition(t *testing.T) {
	groups := []defs.GroupDef{{Name: "Super", Requirements: defs.GroupRequirements{
		MinUploaded: "5 TiB", MinRealUploaded: "1 TiB", MinRatio: 0.4,
	}}}
	stale := map[string]string{"uploaded": "5 TiB", "ratio": "0.4"} // saved before real upload existed
	merged := models.MergedStats{
		"uploaded": statField("6 TiB"), "ratio": statField("1.0"), "real_uploaded": statField("100 GiB"),
	}

	rows, met, total := evaluateTargetRows(models.Tracker{ID: "t1", TargetGroup: "super", Targets: stale}, merged, groups)
	if len(rows) != 3 || met != 2 || total != 3 {
		t.Fatalf("group target: rows=%+v met=%d total=%d, want 2 of 3 (real upload unmet)", rows, met, total)
	}

	_, met, total = evaluateTargetRows(models.Tracker{ID: "t1", Targets: stale}, merged, groups)
	if met != 2 || total != 2 {
		t.Errorf("manual targets: met=%d total=%d, want the stored 2 of 2", met, total)
	}

	_, met, total = evaluateTargetRows(models.Tracker{ID: "t1", TargetGroup: "Gone", Targets: stale}, merged, groups)
	if met != 2 || total != 2 {
		t.Errorf("vanished group: met=%d total=%d, want the stored 2 of 2", met, total)
	}
}

// TestTrackerViewShowsCurrentGroupTargets: the tracker list the page reads
// carries the group's current requirements, so the card, the chart lines and
// "Eligible now" agree with the alerts.
func TestTrackerViewShowsCurrentGroupTargets(t *testing.T) {
	d := testDeps(t)
	dir := t.TempDir()
	for _, sub := range []string{"types", "trackers"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	typeJSON := `{"schema_version":1,"key":"fam","label":"Family","api":{"kind":"unit3d"}}`
	trackerJSON := `{"schema_version":1,"key":"t","name":"T","url":"https://t.example","type":"fam",
		"groups":[{"name":"Super","requirements":{"min_uploaded":"5 TiB","min_real_uploaded":"1 TiB"}}]}`
	if err := os.WriteFile(filepath.Join(dir, "types", "fam.json"), []byte(typeJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "trackers", "t.json"), []byte(trackerJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := defs.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	d.Reg = reg

	v := toView(d, models.Tracker{ID: "t1", URL: "https://t.example", Type: "fam",
		TargetGroup: "Super", Targets: map[string]string{"uploaded": "5 TiB"}})
	if v.Targets["real_uploaded"] != "1 TiB" || v.Targets["uploaded"] != "5 TiB" {
		t.Errorf("view targets = %v, want the group's current requirements", v.Targets)
	}
	manual := toView(d, models.Tracker{ID: "t2", URL: "https://t.example", Type: "fam",
		Targets: map[string]string{"uploaded": "9 TiB"}})
	if len(manual.Targets) != 1 || manual.Targets["uploaded"] != "9 TiB" {
		t.Errorf("manual view targets = %v, want them unchanged", manual.Targets)
	}
}
