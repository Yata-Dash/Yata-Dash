package api

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/parse"
	"github.com/Yata-Dash/Yata-Dash/internal/store"
)

// What the torrent clients know of each tracker: qui, and those read
// directly (torrentsources.go). The names say qui, which came first: they are
// stored, and alert rules use them.
//
// QUI seedsize: the size of the torrents qui says are being seeded on each
// tracker, added up from its torrent list (see quitorrents.go). qui's own
// per-tracker totals won't do: they include paused and unfinished torrents,
// which a tracker doesn't count.
// When Settings.QUISeedsizeMode is on, that number is written into each
// matching tracker's "qui" stat layer as seed_size, where the merge slots it
// under or over scrapes per the mode (never over the tracker's own API — see
// stats.Engine.Merged). It's a client-side calculation over one (or a few)
// qBittorrent instances, so it can undercount for multi-client or seedbox
// setups; the tracker-reported figure is always the truth for progressions.

// quiMu serializes everything that writes qui layers: a refresh pass, and
// settling them after a settings change. It is held across the pass's qui
// requests (10 s timeout each), so a settings change waits for the pass in
// flight instead of racing it. Only background work takes it.
var quiMu sync.Mutex

// quiWork counts the settle passes a settings save has started.
var quiWork sync.WaitGroup

// quiConf is what a qui pass depends on. A pass whose settings changed while
// it ran drops its results: it would write the old address's numbers, or
// counts that were just switched off, and nothing after it would correct them.
type quiConf struct {
	clients          string // which are read, and how they are reached
	seedMode         string
	seedTime, alerts bool
}

func quiConfOf(s models.Settings) quiConf {
	var clients strings.Builder
	for _, c := range s.TorrentClients {
		if c.Enabled {
			fmt.Fprintf(&clients, "%q %q %q %q %q %v %q\n", c.ID, c.Kind, c.URL, c.Username, c.Password, c.Instances, c.BackupFor)
		}
	}
	return quiConf{clients: clients.String(), seedMode: s.QUISeedsizeMode, seedTime: s.QUISeedTimeEstimate, alerts: s.QUIAlertsEnabled}
}

// sameSource: both read the same clients, so what one stored the other may keep.
func (c quiConf) sameSource(o quiConf) bool {
	return c.clients == o.clients
}

func quiSeedOn(s models.Settings) bool {
	return s.QUISeedsizeMode == "missing" || s.QUISeedsizeMode == "prefer"
}

// settleQUI brings every tracker's qui layer in line with the current
// settings, after any pass in flight: a fresh pass when qui is set up, then
// whatever a feature switched off (or a qui no longer set up) left behind is
// removed. Started by a settings save that changed anything qui reads; from is
// what qui was read with before it.
//
// When the clients changed, nothing the old ones reported is kept: the new
// ones' answer replaces it, and a new one that doesn't answer leaves no seed
// size and no counts. Otherwise the old one's numbers, stored by an earlier
// pass or by one that was finishing as the settings changed, would stand as
// the new one's for as long as it is down.
func settleQUI(d *Deps, from quiConf) {
	quiMu.Lock()
	defer quiMu.Unlock()
	moved := !quiConfOf(d.Cfg.Settings()).sameSource(from)
	written := refreshQUILocked(d, moved)
	set := d.Cfg.Settings()
	configured := len(torrentSources(d, set)) > 0
	for _, t := range d.Cfg.Trackers() {
		// After a move, only what the new qui just wrote may stay.
		current := !moved || written[t.ID]
		stripQUIFieldsOf(d, t.ID, func(field string) bool {
			return current && configured && quiFieldOn(set, field)
		})
	}
}

// refreshQUI reads every torrent client once and rewrites the qui stat
// layer of every enabled tracker with whatever is switched on: seed size
// (Settings.QUISeedsizeMode), average seed time (Settings.QUISeedTimeEstimate)
// and the per-tracker problem and still-need-seeding counts the alert rules
// read (Settings.QUIAlertsEnabled). One writer, because the layer is
// replaced wholesale — two independent halves would each wipe the other's
// fields. No-op when neither is on or no client is set up. Errors are logged
// and skipped: qui being down must never disturb a refresh cycle.
//
// Absence is the honest answer whenever qui cannot be read: a rule on
// qui_unregistered must go quiet then, not read 0 and announce "all clear".
// So a tracker's counts are written only when every client that could have
// torrents there answered — a floor from those that did would under-report
// exactly when the user most needs the number — and the previous counts are
// carried across otherwise. clientmemory.go knows where one that is down had
// torrents.
func refreshQUI(d *Deps) {
	quiMu.Lock()
	defer quiMu.Unlock()
	refreshQUILocked(d, false)
}

// refreshQUILocked is one pass; fresh: carry nothing over from the stored
// layer, which another qui wrote. Returns the trackers whose layer it wrote.
func refreshQUILocked(d *Deps, fresh bool) (written map[string]bool) {
	set := d.Cfg.Settings()
	conf := quiConfOf(set)
	seedOn := quiSeedOn(set)
	timeOn := set.QUISeedTimeEstimate
	alertsOn := set.QUIAlertsEnabled
	if fresh || !alertsOn {
		d.quiNeeds.clear()
	}
	sources := torrentSources(d, set)
	if len(sources) == 0 {
		clientMemories{}.remember(d)
		return nil
	}
	if !seedOn && !timeOn && !alertsOn {
		return nil
	}

	// Each torrent is counted once, under the host it announces to, so a
	// tracker's hosts add up, within a client and across them.
	past := recallClients(d, set)
	got, ok := readClients(d, sources, past, alertsOn)
	if !ok {
		return nil // none answered — keep whatever layers exist rather than wiping
	}
	snaps := got.snaps
	if slices.ContainsFunc(snaps, func(s *clientSnapshot) bool { return s.truncated }) {
		d.logWarnf("qui: more than %d torrents in a problem class — counts are a floor", quiProblemLimit)
	}

	var groups [][]string
	groupsUnread := false
	for _, c := range set.TorrentClients {
		if c.Kind != models.ClientQUI || !c.Enabled {
			continue
		}
		g, err := quiCustomizations(c.URL, c.Password)
		if errors.Is(err, errQUIRefused) && !got.silent[c.ID] {
			err = nil // it goes without; from one that is down, that is a proxy's answer
		}
		if err == nil {
			got.memory[c.ID] = clientMemory{Of: clientKey(c), Groups: g}
		} else if last, ok := past[c.ID]; ok {
			// They hardly ever change, and a backup that stands in for a qui
			// that is down needs them.
			got.memory[c.ID], g = last, last.Groups
		} else {
			groupsUnread = true
			// Without them a tracker's mirror domains go uncounted, so anything
			// added up from the torrents this pass would be a guess.
			d.logWarnf("qui: torrents unavailable: %s tracker customizations: %v", c.Name, err)
			for i := range snaps {
				snaps[i].seed = nil
			}
		}
		groups = append(groups, g...)
	}
	seedHosts := quiSeedHosts(d, groups)
	// First: were it older than the layers, a client's newest trackers would be
	// missing from it.
	if !got.memory.remember(d) {
		return nil
	}

	needs := map[string]*quiInstanceNeed{}
	loading := map[string]bool{} // clients whose needs aren't all known yet
	for _, snap := range snaps {
		if snap.seed != nil {
			needs[snap.id] = &quiInstanceNeed{unregistered: snap.unregistered}
		}
	}

	written = map[string]bool{}
	for _, t := range shownTrackers(d) {
		if !t.Enabled {
			continue
		}
		siteHosts := trackerSiteHosts(d, t.URL)
		if len(siteHosts) == 0 {
			continue
		}
		existing := map[string]store.FieldValue{}
		if layers, err := d.Stats.DB.Layers(t.ID); err == nil && !fresh {
			existing = layers[string(models.SourceQUI)]
		}
		layer := map[string]any{}

		var total, unsure int64
		var times quiSeedTimes
		// A client that is down, or unreadable, and had torrents here: what the
		// others have isn't all of it.
		seedPartial := groupsUnread || slices.ContainsFunc(got.gaps, func(g clientGap) bool { return g.torrents && g.on(seedHosts[t.ID]) })
		for _, snap := range snaps {
			if snap.seed == nil {
				continue
			}
			size, maybe := snap.seed.on(seedHosts[t.ID])
			total, unsure = total+size, unsure+maybe
			times = times.plus(snap.seed.timesOn(seedHosts[t.ID]))
		}
		if timeOn {
			old, had := existing["avg_seed_time"]
			switch {
			case had && seedPartial:
				layer["avg_seed_time"] = old.Value // the rest could be anything
			case times.seconds > 0:
				layer["avg_seed_time"] = times.seconds / times.torrents
			}
		}
		if seedOn {
			if seedPartial {
				unsure = 1 << 60 // it could hold anything
			}
			old, had := existing["seed_size"]
			switch {
			case had && withinQUISeed(old.Value, total, unsure):
				// What qui can't say right now would make up the difference:
				// not a drop, so nothing changes.
				layer["seed_size"] = old.Value
			case total > 0:
				layer["seed_size"] = parse.BytesToSize(total)
			}
			// else: every client that could have it answered, and none does — cleared.
		}

		if alertsOn {
			if slices.ContainsFunc(got.gaps, func(g clientGap) bool { return g.problems && g.on(seedHosts[t.ID]) }) {
				for k, fv := range existing {
					if strings.HasPrefix(k, "qui_") {
						layer[k] = fv.Value
					}
				}
			} else {
				var c quiProblemCounts
				for _, snap := range snaps {
					s := sumQUIProblems(snap.problems, siteHosts)
					c.Unregistered += s.Unregistered
					c.TrackerDown += s.TrackerDown
					c.TrackerError += s.TrackerError
					c.Errored += s.Errored
				}
				// Zeros are written on purpose: a count that fell to zero is
				// how a "> 0" rule clears, and "qui answered, nothing wrong"
				// is a different fact from "qui did not answer".
				layer["qui_errored"] = c.Errored
				if !slices.ContainsFunc(snaps, func(s *clientSnapshot) bool { return s.noHealth && anyOn(s.hosts, seedHosts[t.ID]) }) {
					layer["qui_unregistered"] = c.Unregistered
					layer["qui_tracker_down"] = c.TrackerDown
					layer["qui_tracker_error"] = c.TrackerError
				}
			}
			if rules := quiNeedRules(d, t); rules != nil {
				var need quiNeed
				unread := seedPartial
				for _, snap := range snaps {
					if snap.seed == nil {
						continue
					}
					n, ok := snap.seed.needing(seedHosts[t.ID], rules)
					need.add(n)
					needs[snap.id].add(trackerLabel(d, t), n)
					if !ok {
						unread, loading[snap.id] = true, true
					}
				}
				if unread {
					for _, k := range quiNeedFields {
						if fv, had := existing[k]; had {
							layer[k] = fv.Value
						}
					}
				} else {
					layer["qui_seed_needed"], layer["qui_seed_stopped"] = need.Total, need.Stopped
				}
			}
		}
		if quiConfOf(d.Cfg.Settings()) != conf {
			// The settle pass the change started runs after this one.
			d.logDebugf("qui: settings changed during the pass; its results are dropped")
			return written
		}
		if d.Stats.SaveQUI(t.ID, layer) == nil {
			written[t.ID] = true
		}
	}
	if alertsOn {
		for id, n := range needs {
			if !loading[id] {
				d.quiNeeds.set(id, *n)
			}
		}
	}
	d.logDebugf("qui: refreshed from %d torrent client(s)", len(snaps))
	return written
}

// quiFieldOn reports whether the setting that writes a qui-layer field is on.
func quiFieldOn(s models.Settings, field string) bool {
	switch {
	case field == "seed_size":
		return quiSeedOn(s)
	case field == "avg_seed_time":
		return s.QUISeedTimeEstimate
	case strings.HasPrefix(field, "qui_"):
		return s.QUIAlertsEnabled
	}
	return true
}

// stripQUIFieldsOf removes from a tracker's qui layer the fields keep doesn't
// want. A pass stops writing a switched-off field, but a value already stored
// would otherwise go on being merged (the counts matching rules) as though it
// were current, and a pass that can't reach qui writes nothing at all. Call
// with quiMu held.
func stripQUIFieldsOf(d *Deps, id string, keep func(field string) bool) {
	layers, err := d.Stats.DB.Layers(id)
	if err != nil {
		return
	}
	layer := map[string]any{}
	had := false
	for k, fv := range layers[string(models.SourceQUI)] {
		if !keep(k) {
			had = true
			continue
		}
		layer[k] = fv.Value
	}
	if had {
		_ = d.Stats.SaveQUI(id, layer)
	}
}

// trackerSiteHosts returns every domain a tracker is known by: its
// configured URL plus, when a def matches, the def's canonical URL, aliases
// and former addresses. Trackers announce on domains the user didn't configure —
// RetroFlix's site is retroflix.net but it announces on retroflix.club,
// which its def lists as an alias.
func trackerSiteHosts(d *Deps, rawURL string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(u string) {
		if h := normalizeHost(hostOfURL(u)); h != "" && !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	add(rawURL)
	if td, ok := d.Reg.TrackerByURL(rawURL); ok {
		add(td.URL)
		for _, a := range slices.Concat(td.Aliases, td.MovedFrom) {
			add(a)
		}
	}
	return out
}

// hostOfURL extracts the hostname of a tracker URL ("" when unparseable).
func hostOfURL(raw string) string {
	if !strings.Contains(raw, "//") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// normalizeHost lowercases and strips the noise prefixes that don't change
// identity ("www."). Ports never appear in announce-host keys.
func normalizeHost(h string) string {
	h = strings.ToLower(strings.TrimSpace(h))
	return strings.TrimPrefix(h, "www.")
}

// hostMatches reports whether an announce host belongs to a tracker site
// host: exact match, or a subdomain of it ("peer.retroflix.club" →
// retroflix.club, "ramjet.speedapp.io" → speedapp.io). A mirror on a
// different registrable name (speedapp.to) matches only where the def lists it
// or qui groups it with one that does. Unrelated trackers (public announce
// hosts, other sites) must never match.
func hostMatches(announce, site string) bool {
	return announce == site || strings.HasSuffix(announce, "."+site)
}

func matchesAny(announce string, sites []string) bool {
	return slices.ContainsFunc(sites, func(site string) bool { return hostMatches(announce, site) })
}
