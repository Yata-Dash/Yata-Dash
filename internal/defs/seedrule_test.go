package defs

import (
	"testing"
	"time"
)

func TestMinSeedTime(t *testing.T) {
	const hour, day, gib = time.Hour, 24 * time.Hour, int64(1) << 30
	tv := &TrackerRules{MinSeedDaysEpisode: 1, MinSeedDaysSeason: 5}
	sized := &TrackerRules{MinSeedHours: 72, MinSeedHoursPerGiB: 5, MinSeedHoursOverGiB: 10, MaxSeedDays: 21, SeedExemptRatio: 1}
	cases := []struct {
		rules *TrackerRules
		name  string
		size  int64
		ratio float64
		want  time.Duration
	}{
		{nil, "A", gib, 0, 0},
		{&TrackerRules{}, "A", gib, 0, 0},
		{&TrackerRules{MinSeedDays: 7}, "A.S01E02", 900 * gib, 50, 7 * day},
		{&TrackerRules{MinSeedDays: 3, MinSeedHours: 80}, "A", gib, 0, 80 * hour},
		// The size has no bearing without a minimum to add it to.
		{&TrackerRules{MinSeedHoursPerGiB: 5}, "A", 20 * gib, 0, 0},

		{tv, "Some.Show.S01E02.1080p", gib, 0, day},
		{tv, "some show s2024 e12", gib, 0, day},
		{tv, "Some.Show.2026.12.01.720p", gib, 0, day},
		{tv, "Some.Show.S01.1080p", gib, 0, 5 * day},
		{tv, "Some.Show.Complete", gib, 0, 5 * day},
		{tv, "Some.Pass3E5.2026", gib, 0, 5 * day},
		// A rule for one kind only leaves the other to the general one.
		{&TrackerRules{MinSeedDays: 2, MinSeedDaysSeason: 9}, "A.S01E02", gib, 0, 2 * day},

		{sized, "A", 4 * gib, 0, 72 * hour},
		{sized, "A", 10 * gib, 0, 72 * hour},
		{sized, "A", 12 * gib, 0.99, 82 * hour},
		{sized, "A", 900 * gib, 0, 21 * day},
		{sized, "A", 900 * gib, 1, 0},
	}
	for _, c := range cases {
		if got := c.rules.MinSeedTime(c.name, c.size, c.ratio); got != c.want {
			t.Errorf("%+v: MinSeedTime(%q, %d, %g) = %v, want %v", c.rules, c.name, c.size, c.ratio, got, c.want)
		}
	}
}

func TestHnRImmune(t *testing.T) {
	for label, want := range map[string]bool{
		"Immune to automated HnR warnings": true, "Immune to automated H&R warnings": true,
		"Immune to Hit & Run warnings": true, "No hit and run warnings": true, "Immune from Hit 'n' Runs": true,
		"Hit-and-run immunity": true, "HnR bypass": true, "Imune a avisos automáticos de HnR": true,
		"Immune to inactivity pruning": false, "Immune from ratio watch": false, "Can see who hit the runner": false,
		"Double upload": false, "": false,
	} {
		g := GroupDef{Perks: []GroupPerk{{Label: "Send invites"}, {Label: label}}}
		if got := g.HnRImmune(); got != want {
			t.Errorf("%q: HnRImmune = %v, want %v", label, got, want)
		}
	}
	if (GroupDef{}).HnRImmune() {
		t.Error("a group with no perks is immune")
	}
}
