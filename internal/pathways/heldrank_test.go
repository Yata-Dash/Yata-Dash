package pathways

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Yata-Dash/Yata-Dash/internal/defs"
)

// shopGroups is a ladder whose ranks above Member are bought with points,
// beside a side ladder and a rank staff give, both without a way to buy them.
func shopGroups(bought bool) func(string) []defs.GroupDef {
	points := func(n int) defs.GroupRequirements { return defs.GroupRequirements{MinBonusPoints: n} }
	return func(string) []defs.GroupDef {
		return []defs.GroupDef{
			{Name: "Member"},
			{Name: "Silver", Bought: bought, Requirements: points(100)},
			{Name: "Gold", Bought: bought, Requirements: points(200)},
			{Name: "Seeder", Track: "Seeder", Requirements: defs.GroupRequirements{MinSeedSize: "1 TiB"}},
			{Name: "VIP", Track: "Staff allocated", Requirements: defs.GroupRequirements{Description: "Chosen by staff."}},
			{Name: "Patron"},
		}
	}
}

// A rank is reached when the account holds it or a higher one on its track,
// whatever the stats say now. One that is bought isn't reached by its targets.
func TestHeldRankDecidesARoute(t *testing.T) {
	d := &Data{Routes: []Route{
		{From: "Shop", To: "Forum", Reqs: "Invite forum access", Active: true},
		{From: "Shop", To: "Strict", Reqs: "Silver, ratio >= 1.0", Active: true},
	}}
	d.index()
	invite := func(string) *defs.InviteReqs { return &defs.InviteReqs{MinClass: "Silver"} }

	for _, tc := range []struct {
		name, held       string
		bought           bool
		points           float64
		ready, kept, buy bool
	}{
		{"points spent on the rank", "Silver", true, 5, true, true, false},
		{"a higher rank, points spent", "Gold", true, 5, true, true, false},
		{"case differs", "silver", true, 5, true, true, false},
		{"enough points, not bought", "Member", true, 150, false, false, true},
		{"too few points", "Member", true, 50, false, false, false},
		{"held and still at the targets", "Silver", true, 150, true, false, false},
		{"earned rank, not promoted yet", "Member", false, 150, true, false, false},
		{"earned rank, stats dropped since", "Silver", false, 5, true, true, false},
		// None of these say where the account is on the main ladder, so its
		// targets decide, as they do when the tracker reports no rank.
		{"another track, at the targets", "Seeder", true, 150, true, false, false},
		{"another track, below them", "Seeder", true, 5, false, false, false},
		{"given by staff, below them", "VIP", true, 5, false, false, false},
		{"higher without targets, below them", "Patron", true, 5, false, false, false},
		{"unlisted rank, below them", "Guest", true, 5, false, false, false},
		{"no rank reported, at the targets", "", true, 150, true, false, false},
	} {
		u := UserTracker{TrackerID: "t1", PathwayName: "Shop", Stats: Stats{
			Group: tc.held, AgeDays: 400, Ratio: 2, UploadedGiB: -1, SeedSizeGiB: -1, AvgSeedSec: -1, Uploads: -1, BonusPoints: tc.points,
		}}
		for _, s := range DirectRoutesFrom(d, u, nil, shopGroups(tc.bought), invite) {
			if got := s.ETADays == 0 && !s.HasUnknown; got != tc.ready {
				t.Errorf("%s: %s ready = %v, want %v: %+v", tc.name, s.To, got, tc.ready, s.Reqs)
			}
			ce := s.Reqs[0].Classes[0]
			if ce.Met != tc.ready || ce.Held != tc.kept || ce.Buy != tc.buy {
				t.Errorf("%s: %s rank met=%v held=%v buy=%v, want %v, %v, %v", tc.name, s.To, ce.Met, ce.Held, ce.Buy, tc.ready, tc.kept, tc.buy)
			}
		}
		if got := ReadyTargets(d, []UserTracker{u}, shopGroups(tc.bought), invite)["Forum"]; got != tc.ready {
			t.Errorf("%s: in the ready targets = %v, want %v", tc.name, got, tc.ready)
		}
	}
}

// The page lists a rank's rows as they come, so there is always a list: when the
// rank is held, and when it has no targets to list.
func TestRankRowsAreNeverNull(t *testing.T) {
	d := &Data{Routes: []Route{{From: "Shop", To: "Held", Reqs: "Silver", Active: true}, {From: "Shop", To: "Bare", Reqs: "Member", Active: true}}}
	d.index()
	u := UserTracker{PathwayName: "Shop", Stats: Stats{Group: "Silver", BonusPoints: 5, AgeDays: -1}}
	for _, s := range DirectRoutesFrom(d, u, nil, shopGroups(true), noInviteReqs) {
		b, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), `"reqs":[]`) || strings.Contains(string(b), "null") {
			t.Errorf("%s: %s", s.To, b)
		}
	}
}

// Holding a rank doesn't cover a stat the route asks for itself, even one the
// rank's own targets ask for too.
func TestHeldRankLeavesTheRoutesOwnStats(t *testing.T) {
	groups := func(string) []defs.GroupDef {
		return []defs.GroupDef{{Name: "Member"}, {Name: "Silver", Requirements: defs.GroupRequirements{MinRatio: 1.5}}}
	}
	d := &Data{Routes: []Route{{From: "Shop", To: "Strict", Reqs: "Silver, ratio >= 1.0", Active: true}}}
	d.index()
	for ratio, ready := range map[float64]bool{0.8: false, 1.2: true, 2: true} {
		u := UserTracker{PathwayName: "Shop", Stats: Stats{Group: "Silver", Ratio: ratio, AgeDays: -1}}
		s := DirectRoutesFrom(d, u, nil, groups, noInviteReqs)[0]
		if got := s.ETADays == 0 && !s.HasUnknown; got != ready {
			t.Errorf("ratio %v: ready = %v, want %v: %+v", ratio, got, ready, s.Reqs)
		}
	}
}
