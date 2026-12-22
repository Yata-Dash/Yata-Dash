package api

import (
	"encoding/json"
	"maps"
	"net/url"
	"slices"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

// What each torrent client held when it was last read. One that is down holds
// up only the trackers it had torrents on: on the others, what the rest have is
// all there is. Kept in the database, since a client can be down when Yata
// starts.

// clientMemory is that of one torrentSource, by its id; or, under a qui's own
// id, the domains its tracker customizations put together.
type clientMemory struct {
	Of     string     `json:"of"`              // see clientKey
	Hosts  []string   `json:"hosts,omitempty"` // see announceHosts
	Same   string     `json:"same,omitempty"`  // the source it turned out to repeat
	Groups [][]string `json:"groups,omitempty"`
}

// clientKey tells a client from another one under the same id.
func clientKey(c models.TorrentClient) string {
	u, err := url.Parse(c.URL)
	if err != nil {
		return ""
	}
	at := url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path} // no secrets in the database
	return c.Kind + " " + at.String()
}

// clientMemories is what is remembered of the clients as they are set up now.
type clientMemories map[string]clientMemory

func recallClients(d *Deps, set models.Settings) clientMemories {
	kept, err := d.DB.ClientMemory()
	if err != nil {
		d.logErrorf("clients: what they last held could not be read: %v", err)
	}
	out := clientMemories{}
	for _, c := range set.TorrentClients {
		for _, id := range append(sourcesOf(c), c.ID) {
			var m clientMemory
			if json.Unmarshal([]byte(kept[id]), &m) == nil && m.Of == clientKey(c) {
				out[id] = m
			}
		}
	}
	// Two were the same at the addresses they had: neither may have moved.
	for id, m := range out {
		if _, ok := out[m.Same]; !ok {
			m.Same = ""
			out[id] = m
		}
	}
	return out
}

// remember replaces what was kept; false when it couldn't.
func (m clientMemories) remember(d *Deps) bool {
	next := map[string]string{}
	for id, one := range m {
		b, _ := json.Marshal(one)
		next[id] = string(b)
	}
	kept, err := d.DB.ClientMemory()
	if err == nil && !maps.Equal(kept, next) {
		err = d.DB.SetClientMemory(next)
	}
	if err != nil {
		d.logErrorf("clients: what they hold could not be kept: %v", err)
	}
	return err == nil
}

// announceHosts are the hosts a client's torrents announce to; "" is among them
// when it can't say of all, so that they could be any tracker's.
func announceHosts(torrents []quiTorrent) []string {
	seen := map[string]bool{}
	for _, t := range torrents {
		if h := t.host(); h != "" || t.TrackersCount > 0 || t.State == "checkingResumeData" {
			seen[h] = true
		}
	}
	return slices.Sorted(maps.Keys(seen))
}

// anyOn reports whether a torrent on one of these announceHosts could be on the
// tracker that sites belong to.
func anyOn(hosts, sites []string) bool {
	return slices.ContainsFunc(hosts, func(h string) bool { return h == "" || matchesAny(h, sites) })
}

// clientGap is what a pass doesn't know of a client.
type clientGap struct {
	torrents bool     // its torrents, and so what they add up to
	problems bool     // how many have a problem, or whether they are counted already
	hosts    []string // announceHosts, now or when it was last read
	anywhere bool     // not known either
}

func (g clientGap) on(sites []string) bool { return g.anywhere || anyOn(g.hosts, sites) }

// clientsRead is what one pass got from the clients.
type clientsRead struct {
	snaps []*clientSnapshot // each client once
	gaps  []clientGap
	// memory is what to keep for the next one.
	memory clientMemories
	// silent has the ids of the clients that were asked for torrents and gave none.
	silent map[string]bool
}

// readClients reads every source, and works out what is missing. ok is false
// when none answered.
func readClients(d *Deps, sources []torrentSource, past clientMemories, alerts bool) (out clientsRead, ok bool) {
	read := map[string]*clientSnapshot{} // those that gave their torrents
	var snaps []*clientSnapshot
	for _, src := range sources {
		snap := src.snapshot(d, alerts)
		if snap == nil {
			continue
		}
		snap.source = src.id
		snaps = append(snaps, snap)
		if snap.torrents != nil {
			read[src.id] = snap
			snap.hosts = announceHosts(snap.torrents)
		}
	}
	if len(snaps) == 0 {
		return out, false
	}
	itself := func(id string) bool { return read[id] != nil && read[id].id == id } // and not its backup
	// One that isn't read holds nothing up while the same client was read in
	// another way.
	covered := func(id string) bool {
		if read[id] != nil {
			return false
		}
		for other := range read {
			if itself(other) && (past[id].Same == other || past[other].Same == id) {
				return true
			}
		}
		return false
	}
	snaps = slices.DeleteFunc(snaps, func(s *clientSnapshot) bool { return covered(s.source) })
	kept, repeats, unsure := withoutRepeats(d, snaps)
	out.snaps, out.memory = kept, clientMemories{}

	out.silent = map[string]bool{}
	for _, src := range sources {
		out.silent[src.client.ID] = true
	}
	for _, src := range sources {
		if itself(src.id) {
			delete(out.silent, src.client.ID)
		}
	}

	for _, src := range sources {
		snap := read[src.id]
		was, known := past[src.id]
		if itself(src.id) {
			now := clientMemory{Of: clientKey(src.client), Hosts: snap.hosts}
			if same := repeats[src.id]; itself(same) {
				now.Same = same
			} else if !itself(was.Same) {
				now.Same = was.Same // nothing to compare it with this time
			}
			out.memory[src.id] = now
		} else if known {
			if snap != nil { // its backup may hold something else
				was.Hosts = slices.Compact(slices.Sorted(slices.Values(slices.Concat(was.Hosts, snap.hosts))))
			}
			out.memory[src.id] = was
		}
		if repeats[src.id] != "" || covered(src.id) {
			continue
		}
		i := slices.IndexFunc(kept, func(s *clientSnapshot) bool { return s.source == src.id })
		gap := clientGap{torrents: snap == nil, problems: i < 0 || kept[i].problems == nil || unsure[src.id]}
		if snap != nil {
			gap.hosts = snap.hosts
		} else {
			gap.hosts, gap.anywhere = slices.Clone(was.Hosts), !known
			if i >= 0 { // it did say where it has problems
				gap.hosts = slices.AppendSeq(gap.hosts, maps.Keys(kept[i].problems))
			}
		}
		if gap.torrents || gap.problems {
			out.gaps = append(out.gaps, gap)
		}
	}
	return out, true
}
