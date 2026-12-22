package api

import (
	"slices"
	"sync"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/defs"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

// Torrents that still need seeding: those downloaded from a tracker and not
// yet seeded for as long as its rules ask, counted from qui's torrent list.
// Only where the tracker's def gives a seed time. A rank that gets no hit and
// run warnings is counted all the same: its user may still want to know.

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

	// unregistered is how many torrents trackers have dropped, for the bar of a
	// client that doesn't say itself; nil = not known.
	unregistered *int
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
	byInstance map[string]quiInstanceNeed // by torrentSource id
}

func (c *quiNeedCache) get(id string) (quiInstanceNeed, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n, ok := c.byInstance[id]
	return n, ok
}

func (c *quiNeedCache) set(id string, n quiInstanceNeed) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byInstance == nil {
		c.byInstance = map[string]quiInstanceNeed{}
	}
	c.byInstance[id] = n
}

func (c *quiNeedCache) drop(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.byInstance, id)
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

// fullSize includes the files the user chose not to download. A magnet link
// still looking for its files has a size of -1.
func (t quiTorrent) fullSize() int64 { return max(t.TotalSize, t.Size, 0) }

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
// or nil where none are known.
func quiNeedRules(d *Deps, t models.Tracker) *defs.TrackerRules {
	td, ok := d.Reg.TrackerByURL(t.URL)
	if !ok || !td.Rules.HasSeedTime() {
		return nil
	}
	return td.Rules
}
