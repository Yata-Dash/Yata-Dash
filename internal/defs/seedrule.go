package defs

import (
	"regexp"
	"time"
)

// episodeName matches a single episode's name: S01E02, or a dated one.
var episodeName = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:s\d{1,4}[ ._-]?e\d|(?:19|20)\d\d[ ._-]\d\d[ ._-]\d\d(?:\D|$))`)

// MinSeedTime is how long the rules want a torrent seeded for, or 0 when they
// don't say.
func (r *TrackerRules) MinSeedTime(name string, size int64, ratio float64) time.Duration {
	if r == nil || r.SeedExemptRatio > 0 && ratio >= r.SeedExemptRatio {
		return 0
	}
	const day = 24 * time.Hour
	least := time.Duration(r.MinSeedDays) * day
	switch episode := episodeName.MatchString(name); {
	case episode && r.MinSeedDaysEpisode > 0:
		least = time.Duration(r.MinSeedDaysEpisode) * day
	case !episode && r.MinSeedDaysSeason > 0:
		least = time.Duration(r.MinSeedDaysSeason) * day
	case r.MinSeedHours > 0:
		least = time.Duration(r.MinSeedHours) * time.Hour
	}
	if least == 0 {
		return 0
	}
	if over := float64(size)/(1<<30) - r.MinSeedHoursOverGiB; over > 0 {
		least += time.Duration(over * r.MinSeedHoursPerGiB * float64(time.Hour))
	}
	if r.MaxSeedDays > 0 {
		least = min(least, time.Duration(r.MaxSeedDays)*day)
	}
	return least
}

// HasSeedTime reports whether the rules give any minimum seed time.
func (r *TrackerRules) HasSeedTime() bool {
	return r != nil && (r.MinSeedDays > 0 || r.MinSeedHours > 0 || r.MinSeedDaysEpisode > 0 || r.MinSeedDaysSeason > 0)
}

// hnrPerk matches a perk about hit and runs. No tracker lists one that isn't
// an immunity, however it words it and in whatever language.
var hnrPerk = regexp.MustCompile(`(?i)\b(?:hnrs?|h&rs?|hit\W+(?:(?:and|n)\W+)?runs?)\b`)

// HnRImmune reports whether the group gets no hit and run warnings.
func (g GroupDef) HnRImmune() bool {
	for _, p := range g.Perks {
		if hnrPerk.MatchString(p.Label) {
			return true
		}
	}
	return false
}
