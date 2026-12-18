package defs

import "testing"

// A rank change is a promotion or a demotion only along one track. A rank
// staff give, or one on a side ladder, is listed after the main ladder's
// ranks, but holding it isn't above or below them.
func TestRankStepOnlyAlongOneTrack(t *testing.T) {
	groups := []GroupDef{
		{Name: "Member"},
		{Name: "Keeper"},
		{Name: "Porter", Track: "Uploader"},
		{Name: "Courier", Track: "Uploader"},
		{Name: "Elder"},
		{Name: "Sender", Track: "Staff allocated"},
	}
	for _, c := range []struct {
		from, to string
		want     int
	}{
		{"Member", "Keeper", 1},
		{"Elder", "keeper ", -1},
		{"Porter", "Courier", 1},
		{"Keeper", "Keeper", 0},
		{"Keeper", "Nobody", 0},
		{"Member", "Sender", 0},
		{"Sender", "Member", 0},
		{"Keeper", "Porter", 0},
		{"Courier", "Elder", 0},
	} {
		if got := RankStep(groups, c.from, c.to); got != c.want {
			t.Errorf("%s → %s = %d, want %d", c.from, c.to, got, c.want)
		}
	}
}
