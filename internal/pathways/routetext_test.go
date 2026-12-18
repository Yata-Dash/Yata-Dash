package pathways

import (
	"math"
	"testing"

	"github.com/Yata-Dash/Yata-Dash/internal/defs"
)

// TestParseSlashAndQualifiedUploads: "/" separates alternatives like "or", and
// an upload count with a qualifier reads as uploads marked approximate.
func TestParseSlashAndQualifiedUploads(t *testing.T) {
	got := ParseReqs("Comet+/Nova+ and 200 personal uploads/Quasar+ and 200 uploads")
	if len(got) != 1 || got[0].Kind != "any_of" || len(got[0].AnyOf) != 3 {
		t.Fatalf("want one any_of with three alternatives, got %+v", got)
	}
	sets := got[0].AnyOf
	if len(sets[0]) != 1 || sets[0][0].Kind != "class" || !sets[0][0].Plus {
		t.Errorf("alternative 1: %+v", sets[0])
	}
	if len(sets[1]) != 2 || sets[1][1].Kind != "uploads" || sets[1][1].Approx != "personal" || sets[1][1].Value != 200 {
		t.Errorf("alternative 2: %+v", sets[1])
	}
	if len(sets[2]) != 2 || sets[2][1].Kind != "uploads" || sets[2][1].Approx != "" {
		t.Errorf("alternative 3: %+v", sets[2])
	}

	// Class-only slashes are one class requirement, like "or".
	got = ParseReqs("Comet+/Nova+, 9 months")
	if len(got) != 2 || got[0].Kind != "class" || !got[0].Plus || len(got[0].Classes) != 2 ||
		got[0].Classes[0] != "Comet" || got[0].Classes[1] != "Nova" || got[1].Kind != "age" {
		t.Errorf("Comet+/Nova+, 9 months: %+v", got)
	}

	for _, tc := range []struct {
		in, approx string
	}{
		{"5 seeded uploads", "seeded"},
		{"5+ video game uploads", "video game"},
		{"10 music torrents", "music"},
		{"1 active upload", "active"},
		{"10+ uploaded torrents", ""},
		{"1 torrent upload", ""},
	} {
		q := ParseReqs(tc.in)
		if len(q) != 1 || q[0].Kind != "uploads" || q[0].Approx != tc.approx {
			t.Errorf("%q: want uploads, approx %q; got %+v", tc.in, tc.approx, q)
		}
	}

	// Not uploads, and slashes in prose: left for the user to check.
	for _, in := range []string{"100 seeding torrents", "3 moderation-checked Japanese/anime uploads"} {
		if q := ParseReqs(in); len(q) != 1 || q[0].Kind != "unknown" {
			t.Errorf("%q: want unknown, got %+v", in, q)
		}
	}
	if q := ParseReqs("Some profile links/ratio proofs"); len(q) != 1 || len(q[0].Classes) > 1 {
		t.Errorf("a slash in prose must not split it into ranks: %+v", q)
	}
}

// TestApproxUploadsAndAnyOfInviteDedupe: a qualified upload count is measured
// against total uploads with an asterisk, a step met only through it is never
// certain, and the def's invite class is left out when every alternative
// already demands a rank above it.
func TestApproxUploadsAndAnyOfInviteDedupe(t *testing.T) {
	d := &Data{Source: SourceInfo{Name: "test"}, Routes: []Route{
		{From: "Seed", To: "Guess", Reqs: "Platinum+/Gold+ and 20 personal uploads", Active: true},
		{From: "Seed", To: "Exact", Reqs: "Platinum+/Gold+ and 20 uploads", Active: true},
		{From: "Seed", To: "Below", Reqs: "Bronze+/Gold+ and 20 uploads", Active: true},
	}}
	d.index()
	groups := func(name string) []defs.GroupDef {
		if name != "Seed" {
			return nil
		}
		return []defs.GroupDef{
			{Name: "Bronze"},
			{Name: "Gold", Requirements: defs.GroupRequirements{MinAge: "1M"}},
			{Name: "Platinum", Requirements: defs.GroupRequirements{MinAge: "5Y"}},
		}
	}
	gold := func(name string) *defs.InviteReqs {
		if name != "Seed" {
			return nil
		}
		return &defs.InviteReqs{MinClass: "Gold"}
	}
	steps := func(uploads float64) map[string]Step {
		u := UserTracker{TrackerID: "t1", PathwayName: "Seed", Stats: Stats{
			Group: "Gold", AgeDays: 400, UploadedGiB: 2048, Ratio: 2, SeedSizeGiB: -1,
			AvgSeedSec: -1, Uploads: uploads, BonusPoints: -1,
		}}
		out := map[string]Step{}
		for _, s := range DirectRoutesFrom(d, u, map[string]bool{}, groups, gold) {
			out[s.To] = s
		}
		return out
	}

	s := steps(25)
	guess, exact, below := s["Guess"], s["Exact"], s["Below"]
	if len(guess.Reqs) != 1 || len(exact.Reqs) != 1 {
		t.Fatalf("Gold is implied by every alternative, so only the route's row: %q, %q", reqLabels(guess), reqLabels(exact))
	}
	if got := reqLabels(below); len(got) != 2 || got[0] != "Gold" {
		t.Errorf("Bronze+ is below Gold, so the invite class keeps its row: %q", got)
	}
	if !guess.Reqs[0].Met || !guess.Reqs[0].Approx || guess.ETADays != 0 || !guess.HasUnknown {
		t.Errorf("met only through personal uploads: want met, approximate, not certain; got %+v", guess)
	}
	if !exact.Reqs[0].Met || exact.Reqs[0].Approx || exact.ETADays != 0 || exact.HasUnknown {
		t.Errorf("met through total uploads: want met and certain; got %+v", exact)
	}
	row := guess.Reqs[0].AnyOf[1][1]
	if row.Label != "20 personal uploads*" || !row.Approx || row.Note == "" || row.Have != 25 {
		t.Errorf("the personal uploads row: %+v", row)
	}
	if ReadyTargets(d, []UserTracker{{TrackerID: "t1", PathwayName: "Seed", Stats: Stats{
		Group: "Gold", AgeDays: 400, UploadedGiB: 2048, Ratio: 2, SeedSizeGiB: -1, AvgSeedSec: -1, Uploads: 25, BonusPoints: -1,
	}}}, groups, gold)["Guess"] {
		t.Error("a route met only through a stand-in stat must not count as ready")
	}

	// A rank inside an alternative contributes the account age it still
	// needs: Platinum is 5 years, 400 days in.
	if s := s["Exact"]; s.Reqs[0].AnyOf[0][0].ETADays <= 0 {
		t.Errorf("Platinum+ alternative: want its age wait, got %+v", s.Reqs[0].AnyOf[0][0])
	}
	far := &Data{Source: SourceInfo{Name: "test"}, Routes: []Route{
		{From: "Seed", To: "Far", Reqs: "Platinum+ and 20 uploads/Platinum+ and 30 uploads", Active: true},
	}}
	far.index()
	u := UserTracker{TrackerID: "t1", PathwayName: "Seed", Stats: Stats{
		Group: "Gold", AgeDays: 400, Ratio: 2, SeedSizeGiB: -1, AvgSeedSec: -1, Uploads: 5, BonusPoints: -1,
	}}
	if st := DirectRoutesFrom(far, u, map[string]bool{}, groups, gold)[0]; st.ETADays < 5*365-400-1 || !st.HasUnknown {
		t.Errorf("every alternative needs Platinum's 5 years: want about %d days+, got %.0f (unknown %v)", 5*365-400, st.ETADays, st.HasUnknown)
	}

	// Short of the count: the row shows progress on total uploads.
	row = steps(15)["Guess"].Reqs[0].AnyOf[1][1]
	if row.Met || row.Have != 15 || row.Need != 20 {
		t.Errorf("15 of 20 personal uploads: %+v", row)
	}
}

// TestParseStatWordings: the other ways the route text writes account age,
// average seed time and seed size.
func TestParseStatWordings(t *testing.T) {
	const day = 86400.0
	for _, tc := range []struct {
		in    string
		kind  string
		value float64 // days for age, seconds for seedtime, GiB for seed_size
	}{
		{"1 year account age", "age", 365},
		{"Account age >= 4 months minimum", "age", 122},
		{"6 months (180 days)", "age", 183},
		{"3-month average seed time", "seedtime", 3 * 30.44 * day},
		{"1 month average seed time", "seedtime", 30.44 * day},
		{"Average Seedtime>=1month", "seedtime", 30.44 * day},
		{"seedsize > 2TB", "seed_size", 2048},
		{"seedsize>=1TB", "seed_size", 1024},
		{"5 TiB of uploaded", "uploaded", 5120},
	} {
		got := ParseReqs(tc.in)
		if len(got) != 1 || got[0].Kind != tc.kind {
			t.Errorf("%q: want one %s token, got %+v", tc.in, tc.kind, got)
			continue
		}
		v := got[0].Value
		if tc.kind == "age" {
			v = float64(got[0].Days)
		}
		if math.Abs(v-tc.value) > tc.value*0.01 {
			t.Errorf("%q: value %v, want %v", tc.in, v, tc.value)
		}
	}
	// Now every clause of this one reads, so it's two alternatives.
	got := ParseReqs("seedsize > 2TB AND avg. seedtime > 2 months OR avg. seedtime > 5 months")
	if len(got) != 1 || got[0].Kind != "any_of" || len(got[0].AnyOf) != 2 || len(got[0].AnyOf[0]) != 2 {
		t.Errorf("seed size and seed time alternatives: %+v", got)
	}
}
