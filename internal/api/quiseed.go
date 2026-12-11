package api

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/parse"
	"github.com/Yata-Dash/Yata-Dash/internal/store"
)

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

// quiSnapshot is one instance's answer for this refresh.
type quiSnapshot struct {
	id       int
	seed     *quiSeeded                  // nil = unread
	problems map[string]quiProblemCounts // announce host → counts (alerts on only)
}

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
	url, key, seedMode, instances string
	seedTime, alerts              bool
}

func quiConfOf(s models.Settings) quiConf {
	return quiConf{url: s.QUIURL, key: s.QUIAPIKey, seedMode: s.QUISeedsizeMode,
		instances: fmt.Sprint(s.QUIEnabledInstances), seedTime: s.QUISeedTimeEstimate, alerts: s.QUIAlertsEnabled}
}

// sameSource: both read the same qui, so what one stored the other may keep.
func (c quiConf) sameSource(o quiConf) bool {
	return c.url == o.url && c.key == o.key && c.instances == o.instances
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
// When the address, key or instances changed, nothing the old ones reported
// is kept: the new qui's answer replaces it, and a new qui that doesn't
// answer leaves no seed size and no counts. Otherwise the old address's
// numbers, stored by an earlier pass or by one that was finishing as the
// settings changed, would stand as the new one's for as long as it is down.
func settleQUI(d *Deps, from quiConf) {
	quiMu.Lock()
	defer quiMu.Unlock()
	moved := !quiConfOf(d.Cfg.Settings()).sameSource(from)
	written := refreshQUILocked(d, moved)
	set := d.Cfg.Settings()
	configured := set.QUIURL != ""
	for _, t := range d.Cfg.Trackers() {
		// After a move, only what the new qui just wrote may stay.
		current := !moved || written[t.ID]
		stripQUIFieldsOf(d, t.ID, func(field string) bool {
			return current && configured && quiFieldOn(set, field)
		})
	}
}

// refreshQUI polls every enabled qui instance once and rewrites the qui stat
// layer of every enabled tracker with whatever is switched on: seed size
// (Settings.QUISeedsizeMode), average seed time (Settings.QUISeedTimeEstimate)
// and the per-tracker problem and still-need-seeding counts the alert rules
// read (Settings.QUIAlertsEnabled). One writer, because the layer is
// replaced wholesale — two independent halves would each wipe the other's
// fields. No-op when neither is on or qui isn't configured. Errors are logged
// and skipped: qui being down must never disturb a refresh cycle.
//
// Absence is the honest answer whenever qui cannot be read: a rule on
// qui_unregistered must go quiet then, not read 0 and announce "all clear".
// So counts are written only when EVERY instance answered — a floor from the
// instances that did would under-report exactly when the user most needs the
// number — and the previous counts are carried across otherwise.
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
	if (!seedOn && !timeOn && !alertsOn) || set.QUIURL == "" {
		return nil
	}
	instances := set.QUIEnabledInstances
	if len(instances) == 0 {
		instances = []int{1}
	}

	// Each torrent is counted once, under the host it announces to, so a
	// tracker's hosts add up, within an instance and across them.
	var snaps []quiSnapshot
	truncated := false
	problemsComplete := alertsOn // false once any instance's problem fetch fails
	for _, id := range instances {
		first, err := quiTorrentsPage(set.QUIURL, set.QUIAPIKey, id, 0, quiPageSize)
		if err != nil {
			d.logDebugf("qui: instance %d fetch failed: %v", id, err)
			continue
		}
		snap := quiSnapshot{id: id}
		// Warn, not debug: this failing silently is how a qui upgrade left
		// every seed size blank without a word in the log.
		if torrents, err := quiAllTorrents(set.QUIURL, set.QUIAPIKey, id, first); err != nil {
			d.logWarnf("qui: instance %d torrents unavailable: %v", id, err)
		} else {
			snap.seed = quiSeededBy(torrents)
		}
		if alertsOn {
			// A failed problem fetch does not unsay the counts fetch that
			// just succeeded: the seed snapshot is kept, and only the problem
			// counts are treated as unread this pass.
			problems, trunc, err := fetchQUIProblems(set.QUIURL, set.QUIAPIKey, id, first.Counts.Status)
			if err != nil {
				d.logDebugf("qui: instance %d problem counts failed: %v", id, err)
				problemsComplete = false
			} else {
				snap.problems = problems
				truncated = truncated || trunc
			}
		}
		snaps = append(snaps, snap)
	}
	if len(snaps) == 0 {
		return nil // qui unreachable — keep whatever layers exist rather than wiping
	}
	// If some (but not all) instances failed, a tracker legitimately seeding
	// only on a down instance would otherwise read as total==0 and get its
	// layer wiped. Treat that case as unknown rather than confirmed-empty.
	partial := len(snaps) < len(instances)
	problemsComplete = problemsComplete && !partial
	if truncated {
		d.logWarnf("qui: more than %d torrents in a problem class — counts are a floor", quiProblemLimit)
	}

	groups, err := quiCustomizations(set.QUIURL, set.QUIAPIKey)
	if err != nil {
		// Without them a tracker's mirror domains go uncounted, so anything
		// added up from the torrents this pass would be a guess.
		d.logWarnf("qui: torrents unavailable: tracker customizations: %v", err)
		for i := range snaps {
			snaps[i].seed = nil
		}
	}
	seedHosts := quiSeedHosts(d, groups)

	needs := map[int]*quiInstanceNeed{}
	loading := map[int]bool{} // instances whose needs aren't all known yet
	for _, snap := range snaps {
		if snap.seed != nil {
			needs[snap.id] = &quiInstanceNeed{}
		}
	}

	written = map[string]bool{}
	for _, t := range d.Cfg.Trackers() {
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
		seedPartial := partial
		for _, snap := range snaps {
			if snap.seed == nil {
				seedPartial = true // answered, but its torrents weren't readable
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
				unsure = 1 << 60 // an instance is down or unreadable: it could hold anything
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
			// else: every instance answered and none has it — cleared.
		}

		if alertsOn {
			if !problemsComplete {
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
				layer["qui_unregistered"] = c.Unregistered
				layer["qui_tracker_down"] = c.TrackerDown
				layer["qui_tracker_error"] = c.TrackerError
				layer["qui_errored"] = c.Errored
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
	d.logDebugf("qui: refreshed from %d instance(s)", len(snaps))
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
