package api

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/parse"
	"github.com/Yata-Dash/Yata-Dash/internal/store"
)

// QUI seedsize: qui reports, per tracker, the total size of the torrents it
// can see. Up to v1.36 that came with the torrents endpoint, per announce host
// (counts.trackerTransfers[host].totalSize); from v1.37 it comes from the
// tracker-groups endpoint instead (see quiSeedSizes).
// When Settings.QUISeedsizeMode is on, that number is written into each
// matching tracker's "qui" stat layer as seed_size, where the merge slots it
// under or over scrapes per the mode (never over the tracker's own API — see
// stats.Engine.Merged). It's a client-side calculation over one (or a few)
// qBittorrent instances, so it can undercount for multi-client or seedbox
// setups; the tracker-reported figure is always the truth for progressions.

// quiTrackerTransfer is one announce host's totals in the torrents response.
type quiTrackerTransfer struct {
	TotalSize int64 `json:"totalSize"`
}

// quiTorrentsCounts is the (partial) shape of GET
// /api/instances/{id}/torrents?page=0&limit=1: the per-host byte totals that
// feed seed size, and the instance-wide status counts that say which problem
// classes are worth a filtered fetch at all.
type quiTorrentsCounts struct {
	Counts struct {
		Status           map[string]int                `json:"status"`
		TrackerTransfers map[string]quiTrackerTransfer `json:"trackerTransfers"`
	} `json:"counts"`
}

// quiSnapshot is one instance's answer for this refresh.
type quiSnapshot struct {
	seed     map[string]int64            // announce host → max totalSize; nil = unread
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
	alerts                        bool
}

func quiConfOf(s models.Settings) quiConf {
	return quiConf{url: s.QUIURL, key: s.QUIAPIKey, seedMode: s.QUISeedsizeMode,
		instances: fmt.Sprint(s.QUIEnabledInstances), alerts: s.QUIAlertsEnabled}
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
		stripQUIFieldsOf(d, t.ID, current && configured && quiSeedOn(set), current && configured && set.QUIAlertsEnabled)
	}
}

// refreshQUI polls every enabled qui instance once and rewrites the qui stat
// layer of every enabled tracker with whatever is switched on: seed size
// (Settings.QUISeedsizeMode) and the per-tracker problem counts the alert
// rules read (Settings.QUIAlertsEnabled). One writer, because the layer is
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
	alertsOn := set.QUIAlertsEnabled
	if (!seedOn && !alertsOn) || set.QUIURL == "" {
		return nil
	}
	instances := set.QUIEnabledInstances
	if len(instances) == 0 {
		instances = []int{1}
	}

	// Announce host → max totalSize across that host's entries, per instance,
	// SUMMED across instances afterwards. Within one instance a tracker's
	// mirror hosts (speedapp's three announce domains) all report the same
	// torrents, so matching takes the MAX across hosts; across instances the
	// torrent sets are genuinely different boxes, so those add.
	var snaps []quiSnapshot
	truncated := false
	problemsComplete := alertsOn // false once any instance's problem fetch fails
	customs := quiCustomizations(set.QUIURL, set.QUIAPIKey)
	for _, id := range instances {
		u := fmt.Sprintf("%s/api/instances/%d/torrents?page=0&limit=1", set.QUIURL, id)
		body, _, err := quiFetch(u, set.QUIAPIKey)
		if err != nil {
			d.logDebugf("qui: instance %d fetch failed: %v", id, err)
			continue
		}
		var data quiTorrentsCounts
		if err := json.Unmarshal(body, &data); err != nil {
			d.logDebugf("qui: instance %d parse failed: %v", id, err)
			continue
		}
		snap := quiSnapshot{}
		if seedOn {
			// Warn, not debug: this failing silently is how a qui upgrade
			// left every seed size blank without a word in the log.
			seed, err := quiSeedSizes(set.QUIURL, set.QUIAPIKey, id, data.Counts.TrackerTransfers, customs)
			if err != nil {
				d.logWarnf("qui: instance %d seed sizes unavailable: %v", id, err)
			} else {
				snap.seed = seed
			}
		}
		if alertsOn {
			// A failed problem fetch does not unsay the counts fetch that
			// just succeeded: the seed snapshot is kept, and only the problem
			// counts are treated as unread this pass.
			problems, trunc, err := fetchQUIProblems(set.QUIURL, set.QUIAPIKey, id, data.Counts.Status)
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

		if seedOn {
			var total int64
			seedPartial := partial
			for _, snap := range snaps {
				if snap.seed == nil {
					seedPartial = true // answered, but its seed sizes weren't readable
					continue
				}
				// MAX across every candidate domain, not a sum: a tracker's
				// alias domains (retroflix.net / retroflix.club) and mirror
				// hosts all announce the same torrents.
				var best int64
				for h, size := range snap.seed {
					for _, site := range siteHosts {
						if hostMatches(h, site) && size > best {
							best = size
						}
					}
				}
				total += best
			}
			switch {
			case total > 0:
				layer["seed_size"] = parse.BytesToSize(total)
			case seedPartial:
				// An instance is down (or its seed sizes couldn't be read) and
				// this tracker read zero — ambiguous, keep what it had rather
				// than risk wiping real data.
				if fv, ok := existing["seed_size"]; ok {
					layer["seed_size"] = fv.Value
				}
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
	d.logDebugf("qui: refreshed from %d instance(s)", len(snaps))
	return written
}

// quiSeedSizes returns one instance's announce host → total size.
//
// Up to qui v1.36 the torrents response carried per-host totals
// (counts.trackerTransfers), passed in as transfers; present, even empty, it is
// the answer. From v1.37 that block is gone and the totals come from
// GET /api/instances/{id}/tracker-groups, one row per group. A group is named
// after its tracker customization's display name ("Aither"), or after the
// domain itself when there is none ("blutopia.cc"), so display names are
// turned back into their domains with the customizations list. Groups that
// are neither ("Public", "No tracker") match no tracker and are harmless.
func quiSeedSizes(base, key string, id int, transfers map[string]quiTrackerTransfer, customs func() (map[string][]string, error)) (map[string]int64, error) {
	seed := map[string]int64{}
	add := func(host string, size int64) {
		if h := normalizeHost(host); h != "" && size > seed[h] {
			seed[h] = size
		}
	}
	if transfers != nil {
		for host, tt := range transfers {
			add(host, tt.TotalSize)
		}
		return seed, nil
	}
	body, _, err := quiFetch(fmt.Sprintf("%s/api/instances/%d/tracker-groups", base, id), key)
	if err != nil {
		return nil, fmt.Errorf("tracker groups: %w", err)
	}
	var resp struct {
		Groups []struct {
			Group string `json:"group"`
			Size  int64  `json:"size"`
		} `json:"groups"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("tracker groups: %w", err)
	}
	names, err := customs()
	if err != nil {
		return nil, fmt.Errorf("tracker customizations: %w", err)
	}
	for _, g := range resp.Groups {
		name := strings.TrimSpace(g.Group)
		if domains, ok := names[name]; ok {
			for _, dom := range domains {
				add(dom, g.Size)
			}
			continue
		}
		add(name, g.Size)
	}
	return seed, nil
}

// quiCustomizations returns a loader for qui's tracker customizations as
// display name → domains, fetched at most once per refresh however many
// instances ask (customizations are global, not per instance).
func quiCustomizations(base, key string) func() (map[string][]string, error) {
	var (
		done  bool
		names map[string][]string
		err   error
	)
	return func() (map[string][]string, error) {
		if done {
			return names, err
		}
		done = true
		var body []byte
		body, _, err = quiFetch(base+"/api/tracker-customizations", key)
		if err != nil {
			return nil, err
		}
		var list []struct {
			DisplayName string   `json:"displayName"`
			Domains     []string `json:"domains"`
		}
		if err = json.Unmarshal(body, &list); err != nil {
			return nil, err
		}
		names = map[string][]string{}
		for _, c := range list {
			if n := strings.TrimSpace(c.DisplayName); n != "" {
				names[n] = append(names[n], c.Domains...)
			}
		}
		return names, nil
	}
}

// stripQUIFields removes from every tracker's qui layer the seed size unless
// keepSeed, and the qui_* problem counts unless keepCounts. A pass stops
// writing a switched-off field, but a value already stored would otherwise go
// on being merged (the counts matching rules) as though it were current, and
// a pass that can't reach qui writes nothing at all. Call with quiMu held.
func stripQUIFields(d *Deps, keepSeed, keepCounts bool) {
	for _, t := range d.Cfg.Trackers() {
		stripQUIFieldsOf(d, t.ID, keepSeed, keepCounts)
	}
}

// stripQUIFieldsOf is stripQUIFields for one tracker.
func stripQUIFieldsOf(d *Deps, id string, keepSeed, keepCounts bool) {
	layers, err := d.Stats.DB.Layers(id)
	if err != nil {
		return
	}
	layer := map[string]any{}
	had := false
	for k, fv := range layers[string(models.SourceQUI)] {
		if (k == "seed_size" && !keepSeed) || (strings.HasPrefix(k, "qui_") && !keepCounts) {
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
// retroflix.club, "ramjet.speedapp.io" → speedapp.io). Sibling mirror
// domains on a different registrable name (speedapp.to, speedappio.org)
// don't match — they duplicate a host that does, and the per-instance MAX
// makes that loss free. Unrelated trackers (public announce hosts, other
// sites) must never match.
func hostMatches(announce, site string) bool {
	return announce == site || strings.HasSuffix(announce, "."+site)
}
