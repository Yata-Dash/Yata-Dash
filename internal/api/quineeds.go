package api

import (
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/defs"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

// Torrents that still need seeding: those downloaded from a tracker and not
// yet seeded for as long as its rules ask, counted from qui's torrent list.
// Only where the tracker's def gives a seed time, and not for a rank spared
// hit and run warnings.

// quiNeed counts torrents that still need seeding, and those of them that
// aren't being seeded.
type quiNeed struct {
	Total   int `json:"total"`
	Stopped int `json:"stopped"`
}

func (n *quiNeed) add(o quiNeed) {
	n.Total += o.Total
	n.Stopped += o.Stopped
}

// quiNeedFields are the stat fields a quiNeed is stored in.
var quiNeedFields = []string{"qui_seed_needed", "qui_seed_stopped"}

// quiInstanceNeed is one instance's count, for its bar on the dashboard.
type quiInstanceNeed struct {
	quiNeed
	Trackers []quiTrackerNeed `json:"trackers"` // most first; only those with any
}

type quiTrackerNeed struct {
	quiNeed
	Name string `json:"name"`
}

func (n *quiInstanceNeed) add(tracker string, o quiNeed) {
	if o.Total == 0 {
		return
	}
	n.quiNeed.add(o)
	n.Trackers = append(n.Trackers, quiTrackerNeed{o, tracker})
	slices.SortStableFunc(n.Trackers, func(a, b quiTrackerNeed) int { return b.Total - a.Total })
}

// quiNeedCache is the last count of each instance. In memory only: the next
// pass brings it back after a restart.
type quiNeedCache struct {
	mu         sync.Mutex
	byInstance map[int]quiInstanceNeed
}

func (c *quiNeedCache) get(id int) (quiInstanceNeed, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n, ok := c.byInstance[id]
	return n, ok
}

func (c *quiNeedCache) set(id int, n quiInstanceNeed) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byInstance == nil {
		c.byInstance = map[int]quiInstanceNeed{}
	}
	c.byInstance[id] = n
}

func (c *quiNeedCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.byInstance = nil
}

// downloaded reports whether enough of a torrent came from the tracker for its
// hit and run rule to apply: over 10%, which is UNIT3D's default and what the
// trackers that say name. An upload or a cross-seed is below it.
func (t quiTorrent) downloaded() bool { return t.Downloaded*10 > t.fullSize() }

// fullSize includes the files the user chose not to download.
func (t quiTorrent) fullSize() int64 { return max(t.TotalSize, t.Size) }

// idle reports whether a torrent isn't being seeded, nor downloaded.
func (t quiTorrent) idle() bool {
	switch t.State {
	case "stoppedUP", "pausedUP", "stoppedDL", "pausedDL", "queuedUP", "error", "missingFiles":
		return true
	}
	return false
}

// needing counts the torrents that still need seeding on the tracker these
// hosts belong to. ok is false while qBittorrent is still loading any of them.
func (s *quiSeeded) needing(hosts []string, rules *defs.TrackerRules) (n quiNeed, ok bool) {
	ok = true
	for h, torrents := range s.downloads {
		if !matchesAny(h, hosts) {
			continue
		}
		for _, t := range torrents {
			seeded := time.Duration(t.SeedingTime) * time.Second
			switch least := rules.MinSeedTime(t.Name, t.fullSize(), t.Ratio); {
			case t.State == "checkingResumeData":
				ok = false
			case seeded >= least:
			case t.idle():
				n.add(quiNeed{1, 1})
			default:
				n.add(quiNeed{1, 0})
			}
		}
	}
	return n, ok
}

// quiNeedRules returns the rules a tracker's torrents are measured against,
// or nil where none apply to this user.
func quiNeedRules(d *Deps, t models.Tracker) *defs.TrackerRules {
	td, ok := d.Reg.TrackerByURL(t.URL)
	if !ok || !td.Rules.HasSeedTime() {
		return nil
	}
	merged, err := d.Stats.Merged(t.ID)
	if err != nil {
		return nil
	}
	groups := groupsFor(d, td, t.ID)
	if i := defs.LadderIndex(groups, mergedFieldString(merged, "group")); i >= 0 && groups[i].HnRImmune() {
		return nil
	}
	return td.Rules
}

// isQUIProblemField: a qui_ field that isn't one of quiNeedFields.
func isQUIProblemField(field string) bool {
	return strings.HasPrefix(field, "qui_") && !slices.Contains(quiNeedFields, field)
}
