package api

import (
	"fmt"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

// torrentSource is one torrent client a pass reads (see refreshQUI): a qui
// instance is one. What the clients hold is added up.
type torrentSource struct {
	id string
	// read returns nil when the client didn't answer. alerts: the per-tracker
	// problem counts are wanted too.
	read func(alerts bool) *clientSnapshot
}

// clientSnapshot is one torrent client's answer for this refresh.
type clientSnapshot struct {
	id        string
	seed      *quiSeeded                  // nil = unread
	problems  map[string]quiProblemCounts // announce host → counts; nil = unread
	truncated bool                        // the problem counts are a floor
}

// torrentSources returns the torrent clients that are set up.
func torrentSources(d *Deps, set models.Settings) []torrentSource {
	if set.QUIURL == "" {
		return nil
	}
	instances := set.QUIEnabledInstances
	if len(instances) == 0 {
		instances = []int{1}
	}
	var out []torrentSource
	for _, id := range instances {
		out = append(out, torrentSource{quiSourceID(id), func(alerts bool) *clientSnapshot {
			return readQUIInstance(d, set, id, alerts)
		}})
	}
	return out
}

func quiSourceID(instance int) string { return fmt.Sprintf("qui/%d", instance) }

func readQUIInstance(d *Deps, set models.Settings, id int, alerts bool) *clientSnapshot {
	first, err := quiTorrentsPage(set.QUIURL, set.QUIAPIKey, id, 0, quiPageSize)
	if err != nil {
		d.logDebugf("qui: instance %d fetch failed: %v", id, err)
		return nil
	}
	snap := &clientSnapshot{id: quiSourceID(id)}
	// Warn, not debug: this failing silently is how a qui upgrade left
	// every seed size blank without a word in the log.
	if torrents, err := quiAllTorrents(set.QUIURL, set.QUIAPIKey, id, first); err != nil {
		d.logWarnf("qui: instance %d torrents unavailable: %v", id, err)
	} else {
		snap.seed = quiSeededBy(torrents)
	}
	if alerts {
		// A failed problem fetch does not unsay the counts fetch that just
		// succeeded: the seed snapshot is kept, and only the problem counts
		// are unread this pass.
		problems, truncated, err := fetchQUIProblems(set.QUIURL, set.QUIAPIKey, id, first.Counts.Status)
		if err != nil {
			d.logDebugf("qui: instance %d problem counts failed: %v", id, err)
		} else {
			snap.problems, snap.truncated = problems, truncated
		}
	}
	return snap
}
