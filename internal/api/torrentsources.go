package api

import (
	"cmp"
	"errors"
	"fmt"
	"slices"

	"github.com/Yata-Dash/Yata-Dash/internal/config"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/torrentclient"
)

// torrentSource is what a pass reads as one (see refreshQUI): a client read
// directly, or one instance of a qui. What they all hold is added up.
type torrentSource struct {
	id     string
	client models.TorrentClient
	// read returns nil when the client didn't answer. alerts: the per-tracker
	// problem counts are wanted too.
	read func(alerts bool) *clientSnapshot
	// backup is read in its place while its torrents can't be; nil = none.
	backup *torrentSource
}

// snapshot reads a source, or its backup where that one can and it can't.
func (s torrentSource) snapshot(d *Deps, alerts bool) *clientSnapshot {
	snap := s.read(alerts)
	if s.backup == nil {
		return snap
	}
	if snap != nil && snap.torrents != nil {
		d.quiNeeds.drop(s.backup.id) // or its bar would begin with those of last time
		return snap
	}
	b := s.backup.read(alerts)
	if b == nil {
		return snap
	}
	d.logDebugf("clients: %s can't be read: %s stands in for it", s.id, s.backup.client.Name)
	return b
}

// clientSnapshot is one torrent client's answer for this refresh.
type clientSnapshot struct {
	id        string // the source's that was read
	source    string // the one it counts as: that of the client it is the backup for, or its own
	client    models.TorrentClient
	torrents  []quiTorrent                // nil = unread
	seed      *quiSeeded                  // what they add up to; nil = unread
	problems  map[string]quiProblemCounts // announce host → counts; nil = unread
	truncated bool                        // the problem counts are a floor
	// noHealth: the client can't say what its trackers answer, so only the
	// errored torrents among the problems are counted.
	noHealth     bool
	unregistered *int     // see quiInstanceNeed
	hosts        []string // see announceHosts
}

// instanceSource is the id of one instance of a qui as a source.
func instanceSource(client string, instance int) string {
	return fmt.Sprintf("%s/%d", client, instance)
}

// sourcesOf returns the ids of what a client is read as.
func sourcesOf(c models.TorrentClient) []string {
	if c.Kind != models.ClientQUI {
		return []string{c.ID}
	}
	var out []string
	for _, n := range c.Instances {
		out = append(out, instanceSource(c.ID, n))
	}
	return out
}

// clientRoles splits the clients that are switched on into those that are read,
// and the backups by the source each stands in for. The backup of one that is
// switched off, or of an instance that isn't chosen, is read like any other.
func clientRoles(set models.Settings) (read []models.TorrentClient, backups map[string]models.TorrentClient) {
	sources := map[string]bool{}
	for _, c := range set.TorrentClients {
		if c.Enabled && c.BackupFor == "" {
			for _, id := range sourcesOf(c) {
				sources[id] = true
			}
		}
	}
	backups = map[string]models.TorrentClient{}
	for _, c := range set.TorrentClients {
		switch {
		case !c.Enabled:
		case sources[c.BackupFor]:
			backups[c.BackupFor] = c
		default:
			read = append(read, c)
		}
	}
	return read, backups
}

// torrentSources returns the sources a pass reads.
func torrentSources(d *Deps, set models.Settings) []torrentSource {
	direct := func(c models.TorrentClient) torrentSource {
		return torrentSource{id: c.ID, client: c, read: func(alerts bool) *clientSnapshot { return readDirect(d, c, alerts) }}
	}
	var out []torrentSource
	clients, backups := clientRoles(set)
	for _, c := range clients {
		if c.Kind != models.ClientQUI {
			out = append(out, direct(c))
			continue
		}
		for _, n := range c.Instances {
			out = append(out, torrentSource{id: instanceSource(c.ID, n), client: c, read: func(alerts bool) *clientSnapshot {
				return readQUIInstance(d, c, n, alerts)
			}})
		}
	}
	for i := range out {
		if b, ok := backups[out[i].id]; ok {
			src := direct(b)
			out[i].backup = &src
		}
	}
	return out
}

func readQUIInstance(d *Deps, c models.TorrentClient, id int, alerts bool) *clientSnapshot {
	first, err := quiTorrentsPage(c.URL, c.Password, id, 0, quiPageSize)
	if err != nil {
		d.logDebugf("qui: %s instance %d fetch failed: %v", c.Name, id, err)
		return nil
	}
	snap := &clientSnapshot{id: instanceSource(c.ID, id), client: c}
	// Warn, not debug: this failing silently is how a qui upgrade left
	// every seed size blank without a word in the log.
	if torrents, err := quiAllTorrents(c.URL, c.Password, id, first); err != nil {
		d.logWarnf("qui: %s instance %d torrents unavailable: %v", c.Name, id, err)
	} else {
		snap.torrents, snap.seed = torrents, quiSeededBy(torrents)
	}
	if alerts {
		// A failed problem fetch does not unsay the counts fetch that just
		// succeeded: the seed snapshot is kept, and only the problem counts
		// are unread this pass.
		problems, truncated, err := fetchQUIProblems(c.URL, c.Password, id, first.Counts.Status)
		if err != nil {
			d.logDebugf("qui: %s instance %d problem counts failed: %v", c.Name, id, err)
		} else {
			snap.problems, snap.truncated = problems, truncated
		}
	}
	return snap
}

func readDirect(d *Deps, c models.TorrentClient, alerts bool) *clientSnapshot {
	list, err := d.direct.client(c).Torrents()
	if err != nil {
		log := d.logWarnf
		if errors.Is(err, torrentclient.ErrUnreachable) {
			log = d.logDebugf // switched off: nothing to do about it
		}
		log("%s: %s torrents unavailable: %v", c.Kind, c.Name, err)
		return nil
	}
	snap := &clientSnapshot{id: c.ID, client: c, torrents: make([]quiTorrent, 0, len(list.Torrents)), noHealth: list.NoHealth}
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

// withoutRepeats leaves out a source that is the same qBittorrent or Deluge as
// one of another client's, or everything in it would count twice: one that a
// qui manages and is read directly too, say, where qui's stays. repeats has the
// source each is the same as. unsure are those it can't be told of, because
// their torrents weren't read.
func withoutRepeats(d *Deps, snaps []*clientSnapshot) (kept []*clientSnapshot, repeats map[string]string, unsure map[string]bool) {
	repeats, unsure = map[string]string{}, map[string]bool{}
	snaps = slices.Clone(snaps)
	slices.SortStableFunc(snaps, func(a, b *clientSnapshot) int { return cmp.Compare(a.direct(), b.direct()) })
	for _, s := range snaps {
		// Those it could be the same as: what qui manages is qBittorrent.
		others := slices.DeleteFunc(slices.Clone(kept), func(k *clientSnapshot) bool {
			return k.client.ID == s.client.ID || (k.client.Kind == models.ClientDeluge) != (s.client.Kind == models.ClientDeluge)
		})
		if i := slices.IndexFunc(others, func(k *clientSnapshot) bool { return sameClient(s.torrents, k.torrents) }); i >= 0 {
			d.logDebugf("clients: %s is the same as %s: counted once", s.id, others[i].id)
			repeats[s.source] = others[i].source
			continue
		}
		for _, k := range others {
			unsure[s.source] = unsure[s.source] || s.torrents == nil
			unsure[k.source] = unsure[k.source] || k.torrents == nil
		}
		kept = append(kept, s)
	}
	return kept, repeats, unsure
}

// sameSource returns the source a client read directly turns out to be the same
// as, "" for none: what it could be the backup for.
func sameSource(d *Deps, set models.Settings, c models.TorrentClient) string {
	var mine []quiTorrent
	for _, o := range set.TorrentClients {
		if !o.Enabled || o.ID == c.ID {
			continue
		}
		for i, source := range sourcesOf(o) {
			if !config.CanBackUp(set.TorrentClients, c, source) {
				continue
			}
			if mine == nil {
				snap := readDirect(d, c, false)
				if snap == nil {
					return ""
				}
				mine = snap.torrents
			}
			var theirs []quiTorrent
			if o.Kind == models.ClientQUI {
				if first, err := quiTorrentsPage(o.URL, o.Password, o.Instances[i], 0, quiPageSize); err == nil {
					theirs, _ = quiAllTorrents(o.URL, o.Password, o.Instances[i], first)
				}
			} else if snap := readDirect(d, o, false); snap != nil {
				theirs = snap.torrents
			}
			if sameClient(theirs, mine) {
				return source
			}
		}
	}
	return ""
}

// direct is 1 for a client read directly and 0 for a qui's instance.
func (s *clientSnapshot) direct() int {
	if s.client.Kind == models.ClientQUI {
		return 0
	}
	return 1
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
	return shared > 0 && shared*2 >= max(len(a), len(b))
}
