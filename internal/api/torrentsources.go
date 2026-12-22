package api

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/torrentclient"
)

// torrentSource is one torrent client a pass reads (see refreshQUI): each qui
// instance is one, and so is each client read directly. What the clients hold
// is added up.
type torrentSource struct {
	id string
	// read returns nil when the client didn't answer. alerts: the per-tracker
	// problem counts are wanted too.
	read func(alerts bool) *clientSnapshot
}

// clientSnapshot is one torrent client's answer for this refresh.
type clientSnapshot struct {
	id        string
	torrents  []quiTorrent                // nil = unread
	seed      *quiSeeded                  // what they add up to; nil = unread
	problems  map[string]quiProblemCounts // announce host → counts; nil = unread
	truncated bool                        // the problem counts are a floor
	// noHealth: the client can't say what its trackers answer, so only the
	// errored torrents among the problems are counted.
	noHealth     bool
	unregistered *int // see quiInstanceNeed
}

const quiSourcePrefix = "qui/"

func quiSourceID(instance int) string { return fmt.Sprint(quiSourcePrefix, instance) }

// torrentSources returns the torrent clients that are set up.
func torrentSources(d *Deps, set models.Settings) []torrentSource {
	var out []torrentSource
	if readsQUI(set) {
		instances := set.QUIEnabledInstances
		if len(instances) == 0 {
			instances = []int{1}
		}
		for _, id := range instances {
			out = append(out, torrentSource{quiSourceID(id), func(alerts bool) *clientSnapshot {
				return readQUIInstance(d, set, id, alerts)
			}})
		}
	}
	for _, k := range directKinds {
		if k.conf(set).URL != "" {
			out = append(out, torrentSource{k.id, func(alerts bool) *clientSnapshot {
				return readDirect(d, k, set, alerts)
			}})
		}
	}
	return out
}

// readsQUI reports whether qui is one of the clients. Its address is filled in
// from the start, so where a client is read directly it takes more than an
// address: a qui that isn't there would leave every count unread.
func readsQUI(set models.Settings) bool {
	return set.QUIURL != "" && (directConfsOf(set) == directConfs{} || set.QUIAPIKey != "" || len(set.QUIEnabledInstances) > 0)
}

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
		snap.torrents, snap.seed = torrents, quiSeededBy(torrents)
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

func readDirect(d *Deps, k directKind, set models.Settings, alerts bool) *clientSnapshot {
	list, err := d.direct.client(k, set).Torrents()
	if err != nil {
		log := d.logWarnf
		if errors.Is(err, torrentclient.ErrUnreachable) {
			log = d.logDebugf // switched off: nothing to do about it
		}
		log("%s: torrents unavailable: %v", k.id, err)
		return nil
	}
	snap := &clientSnapshot{id: k.id, torrents: make([]quiTorrent, 0, len(list.Torrents)), noHealth: list.NoHealth}
	unregistered := 0
	for _, t := range list.Torrents {
		if t.Health == torrentclient.Unregistered {
			unregistered++
		}
		snap.torrents = append(snap.torrents, quiTorrent{
			Hash: t.Hash, Name: t.Name, Tracker: t.Tracker, TrackersCount: t.TrackersCount, State: t.State,
			Progress: t.Progress, Size: t.Size, TotalSize: t.TotalSize, Downloaded: t.Downloaded, Ratio: t.Ratio,
			SeedingTime: t.SeedingTime, AddedOn: t.AddedOn, Health: t.Health,
		})
	}
	snap.seed = quiSeededBy(snap.torrents)
	if !snap.noHealth {
		snap.unregistered = &unregistered
	}
	if alerts {
		snap.problems = problemsOf(snap.torrents)
	}
	return snap
}

// problemsOf counts the problem torrents by announce host, as fetchQUIProblems
// does from what qui says.
func problemsOf(torrents []quiTorrent) map[string]quiProblemCounts {
	out := map[string]quiProblemCounts{}
	for _, t := range torrents {
		h := t.host()
		if h == "" {
			continue
		}
		c := out[h]
		switch t.Health {
		case torrentclient.Unregistered:
			c.Unregistered++
		case torrentclient.TrackerDown:
			c.TrackerDown++
		case torrentclient.TrackerError:
			c.TrackerError++
		}
		if t.State == "error" || t.State == "missingFiles" {
			c.Errored++
		}
		out[h] = c
	}
	return out
}

// withoutRepeats leaves a client read directly out where qui manages the same
// one, or everything in it would count twice. unsure: a qui instance's torrents
// weren't read, so it can't be told.
func withoutRepeats(d *Deps, snaps []*clientSnapshot) (kept []*clientSnapshot, unsure bool) {
	var direct []*clientSnapshot
	for _, s := range snaps {
		if strings.HasPrefix(s.id, quiSourcePrefix) {
			kept = append(kept, s)
		} else {
			direct = append(direct, s)
		}
	}
	instances := kept
	for _, s := range direct {
		if slices.ContainsFunc(instances, func(qui *clientSnapshot) bool { return sameClient(s.torrents, qui.torrents) }) {
			d.logDebugf("%s: qui has the same client: counted once", s.id)
			continue
		}
		unsure = unsure || slices.ContainsFunc(instances, func(qui *clientSnapshot) bool { return qui.torrents == nil })
		kept = append(kept, s)
	}
	return kept, unsure
}

// sameClient: both lists come from one client, read moments apart. The same
// torrent in two clients was added to each at its own time.
func sameClient(a, b []quiTorrent) bool {
	type key struct {
		hash  string
		added int64
	}
	in := map[key]bool{}
	for _, t := range b {
		in[key{t.Hash, t.AddedOn}] = true
	}
	shared := 0
	for _, t := range a {
		if in[key{t.Hash, t.AddedOn}] {
			shared++
		}
	}
	return shared > 0 && shared*2 >= len(a)
}
