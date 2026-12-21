package pathways

import (
	"math"
	"testing"

	"github.com/Yata-Dash/Yata-Dash/internal/defs"
)

// paceGroups is a made-up ladder on "Home": Grove takes upload and seed size,
// Maker takes uploads made (a count, with no daily rate to project), Elder
// takes a year of account age, Ancient three. Patient takes two years and the
// upload Grove does; Seeder an average seed time; Patron is bought, once
// there are the bonus points.
func paceGroups(name string) []defs.GroupDef {
	if name != "Home" {
		return nil
	}
	return []defs.GroupDef{
		{Name: "Grove", Requirements: defs.GroupRequirements{MinUploaded: "1 TiB", MinSeedSize: "500 GiB"}},
		{Name: "Maker", Requirements: defs.GroupRequirements{MinUploads: 1}},
		{Name: "Elder", Requirements: defs.GroupRequirements{MinAge: "1Y"}},
		{Name: "Ancient", Requirements: defs.GroupRequirements{MinAge: "3Y"}},
		{Name: "Patient", Requirements: defs.GroupRequirements{MinAge: "2Y", MinUploaded: "1 TiB"}},
		{Name: "Seeder", Requirements: defs.GroupRequirements{MinSeedtime: "30D"}},
		{Name: "Patron", Bought: true, Requirements: defs.GroupRequirements{MinBonusPoints: 100}},
	}
}

func paceData(routes ...Route) *Data {
	for i := range routes {
		routes[i].Active = true
	}
	d := &Data{Source: SourceInfo{Name: "test"}, Routes: routes}
	d.index()
	return d
}

// paceUser is on Home, 400 days old, measuring everything unless told otherwise.
func paceUser(edit func(*UserTracker)) UserTracker {
	u := UserTracker{
		TrackerID: "t1", PathwayName: "Home",
		Stats: Stats{AgeDays: 400, UploadedGiB: 924, Ratio: 2, SeedSizeGiB: 400,
			AvgSeedSec: -1, Uploads: 0, Adoptions: -1, BonusPoints: -1},
		Rates: Rates{UploadGiB: 2, SeedSizeGiB: 5},
	}
	if edit != nil {
		edit(&u)
	}
	return u
}

func onlyPath(t *testing.T, d *Data, u UserTracker) Path {
	t.Helper()
	res := FindPaths(d, []UserTracker{u}, "Target", paceGroups, noInviteReqs)
	if len(res.Paths) != 1 {
		t.Fatalf("paths: %d", len(res.Paths))
	}
	return res.Paths[0]
}

// A rank that only needs stats Yata can project is timed by the slowest of
// them at its recent rate, and that route outranks a fixed three-month wait.
func TestPaceTimesStatsAndRanksByIt(t *testing.T) {
	d := paceData(
		Route{From: "Home", To: "Target", Reqs: "Grove+"},
		Route{From: "Away", To: "Target", Days: 90, Reqs: "3 months"},
	)
	home := paceUser(nil) // 100 GiB to upload at 2/day = 50 days; 100 GiB seed size at 5/day = 20
	away := UserTracker{TrackerID: "t2", PathwayName: "Away", Stats: Stats{AgeDays: 0, UploadedGiB: -1,
		Ratio: -1, SeedSizeGiB: -1, AvgSeedSec: -1, Uploads: -1, Adoptions: -1, BonusPoints: -1}}
	res := FindPaths(d, []UserTracker{away, home}, "Target", paceGroups, noInviteReqs)
	if len(res.Paths) != 2 {
		t.Fatalf("paths: %d", len(res.Paths))
	}
	first, second := res.Paths[0], res.Paths[1]
	if first.StartName != "Home" || math.Abs(first.PaceDays-50) > 0.01 || first.PaceUnknown {
		t.Errorf("Home's path first, at 50 days by pace: %+v", first)
	}
	// The age floor is unchanged: no age left, stats still to do.
	if first.TotalETADays != 0 || !first.HasUnknown {
		t.Errorf("age floor: got %v / %v", first.TotalETADays, first.HasUnknown)
	}
	if second.PaceDays != second.TotalETADays || second.PaceUnknown || second.TotalETADays < 90 {
		t.Errorf("the fixed wait is exact: %+v", second)
	}
}

// Nothing a rate can't measure ever turns into a number: an upload count at
// zero, an upload that hasn't grown lately, a stat the tracker doesn't report.
// The estimate stays at what it knows (here nothing) and says something is
// left.
func TestPaceNeverInventsANumber(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reqs  string
		edit  func(*UserTracker)
		known float64
	}{
		{"no uploads made yet", "Maker+", nil, 0},
		{"uploads not reported", "Maker+", func(u *UserTracker) { u.Stats.Uploads = -1 }, 0},
		{"no recent upload", "Grove+", func(u *UserTracker) { u.Rates.UploadGiB = 0 }, 20},
		{"no upload at all, no growth", "Grove+", func(u *UserTracker) { u.Stats.UploadedGiB, u.Rates = 0, Rates{} }, 0},
		{"an upload count beside a projectable stat", "Grove+, 1 upload", nil, 50},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := onlyPath(t, paceData(Route{From: "Home", To: "Target", Reqs: tc.reqs}), paceUser(tc.edit))
			if math.IsNaN(p.PaceDays) || math.IsInf(p.PaceDays, 0) {
				t.Fatalf("pace must be a plain number: %v", p.PaceDays)
			}
			if math.Abs(p.PaceDays-tc.known) > 0.01 || !p.PaceUnknown {
				t.Errorf("want %v days and something unknown, got %v / %v", tc.known, p.PaceDays, p.PaceUnknown)
			}
		})
	}
}

// A projection past two years is no estimate at all, as in the coach; an
// account age that long is still exact.
func TestPaceHorizon(t *testing.T) {
	slow := paceUser(func(u *UserTracker) { u.Rates.UploadGiB = 0.05 }) // 100 GiB at 0.05/day ≈ 5.5 years
	if p := onlyPath(t, paceData(Route{From: "Home", To: "Target", Reqs: "Grove+"}), slow); p.PaceDays != -1 || !p.PaceUnknown {
		t.Errorf("past the horizon: got %v / %v", p.PaceDays, p.PaceUnknown)
	}
	young := paceUser(func(u *UserTracker) { u.Stats.AgeDays = 95 })
	p := onlyPath(t, paceData(Route{From: "Home", To: "Target", Days: 1095, Reqs: "3 years"}), young)
	if p.PaceDays != 1000 || p.PaceUnknown || p.TotalETADays != 1000 {
		t.Errorf("three years of age is exact: %+v", p)
	}
	noJoin := paceUser(func(u *UserTracker) { u.Stats.AgeDays = -1 })
	if p := onlyPath(t, paceData(Route{From: "Home", To: "Target", Days: 30, Reqs: "1 month"}), noJoin); p.PaceDays != -1 {
		t.Errorf("an unknown join date gives no estimate: %v", p.PaceDays)
	}
}

// Of two ranks that either open the route, the pace takes the faster one, even
// where the slower is the one the account-age floor knows exactly.
func TestPaceTakesTheFasterRank(t *testing.T) {
	young := paceUser(func(u *UserTracker) { u.Stats.AgeDays = 65 }) // Elder in 300 days; Grove in 50
	p := onlyPath(t, paceData(Route{From: "Home", To: "Target", Reqs: "Elder or Grove"}), young)
	if math.Abs(p.PaceDays-50) > 0.01 || p.PaceUnknown {
		t.Errorf("Grove by pace, in 50 days: got %v / %v", p.PaceDays, p.PaceUnknown)
	}
}

// A disabled tracker's stats are frozen: no estimate.
func TestPaceDisabled(t *testing.T) {
	u := paceUser(func(u *UserTracker) { u.Disabled = true })
	if p := onlyPath(t, paceData(Route{From: "Home", To: "Target", Reqs: "Grove+"}), u); p.PaceDays != -1 {
		t.Errorf("disabled: %v", p.PaceDays)
	}
}

// The horizon is a stat's, decided before an either/or picks: a stat past it
// can't borrow an account age from another rank, or from the age beside it.
func TestPaceHorizonPerStat(t *testing.T) {
	// 100 GiB at 0.111/day: 900 days, past the horizon. Ancient: 1000 days of age.
	u := paceUser(func(u *UserTracker) { u.Stats.AgeDays, u.Rates.UploadGiB = 95, 100.0/900 })
	p := onlyPath(t, paceData(Route{From: "Home", To: "Target", Reqs: "Ancient or Grove"}), u)
	if math.Abs(p.PaceDays-1000) > 0.01 || p.PaceUnknown {
		t.Errorf("Ancient's exact 1000 days, not Grove's 900-day projection: got %v / %v", p.PaceDays, p.PaceUnknown)
	}
	// Patient: 635 days of age and the same upload. No estimate.
	if p := onlyPath(t, paceData(Route{From: "Home", To: "Target", Reqs: "Patient+"}), u); p.PaceDays != -1 {
		t.Errorf("the age beside it doesn't lend the upload its exemption: got %v", p.PaceDays)
	}
}

// qui's average seed time reads high, so a wait timed from it is a floor.
func TestPaceEstimatedSeedTime(t *testing.T) {
	d := paceData(Route{From: "Home", To: "Target", Reqs: "Seeder+"})
	for _, estimated := range []bool{false, true} {
		u := paceUser(func(u *UserTracker) { u.Stats.AvgSeedSec, u.Stats.AvgSeedEstimated = 10*86400, estimated })
		p := onlyPath(t, d, u)
		if math.Abs(p.PaceDays-20) > 0.01 || p.PaceUnknown != estimated {
			t.Errorf("estimated %v: want 20 days, unknown %v; got %v / %v", estimated, estimated, p.PaceDays, p.PaceUnknown)
		}
	}
}

// Reaching a bought rank's targets doesn't give it: the time to them is a floor.
func TestPaceBoughtRank(t *testing.T) {
	u := paceUser(func(u *UserTracker) { u.Stats.BonusPoints, u.Rates.Bonus = 50, 1 })
	p := onlyPath(t, paceData(Route{From: "Home", To: "Target", Reqs: "Patron+"}), u)
	if math.Abs(p.PaceDays-50) > 0.01 || !p.PaceUnknown {
		t.Errorf("50 days to the points, then the purchase: got %v / %v", p.PaceDays, p.PaceUnknown)
	}
	u.Stats.Group = "Patron"
	if p := onlyPath(t, paceData(Route{From: "Home", To: "Target", Reqs: "Patron+"}), u); p.PaceDays != 0 || p.PaceUnknown {
		t.Errorf("held: nothing left, got %v / %v", p.PaceDays, p.PaceUnknown)
	}
}
