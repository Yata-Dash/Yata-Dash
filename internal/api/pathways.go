package api

import (
	"math"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Yata-Dash/Yata-Dash/internal/defs"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/parse"
	"github.com/Yata-Dash/Yata-Dash/internal/pathways"
)

func registerPathways(r chi.Router, d *Deps) {
	r.Get("/pathways/targets", pathwayTargets(d))
	r.Get("/pathways/paths", pathwayPaths(d))
	r.Get("/pathways/from", pathwayFrom(d))
	r.Get("/pathways/pinned", pathwayPinned(d))
}

// GET /api/pathways/pinned — every pinned chain measured against the user's
// trackers, closest first (see SortPins). Pins are names only and are re-resolved here on
// every read (see PINNED_PATHWAYS_PLAN.md), so a dataset sync can never
// silently drop one: a hop that has gone is reported as such and the user
// decides. Pin and unpin are ordinary settings saves.
func pathwayPinned(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if d.Paths() == nil {
			jsonError(w, "pathways_data_missing", http.StatusNotFound)
			return
		}
		users := mapUserTrackers(d)
		groupsFor, inviteReqsFor := defLookups(d)
		pins := d.Cfg.Settings().PathwayPins
		out := make([]pathways.PinResult, 0, len(pins))
		// Malformed pins (a hand-edited config) are returned too, as
		// "missing": a pin the UI never shows is one the user can never unpin.
		// One through an opted-out tracker isn't: it would show its name.
		paths, gone := pathData(d), optedOutNames(d)
		for _, pin := range pins {
			if slices.ContainsFunc(pin.Hops, func(hop string) bool { return slices.Contains(gone, hop) }) {
				continue
			}
			out = append(out, pathways.EvalPin(paths, pin.Hops, users, groupsFor, inviteReqsFor))
		}
		pathways.SortPins(out)
		jsonOK(w, map[string]any{
			"source": d.Paths().Source,
			"pins":   out,
		})
	}
}

// GET /api/pathways/from?tracker=<id> — active direct routes leaving one of
// the user's trackers, evaluated against live stats (the Tracker Detail
// page's "pathways from here"). 404 when pathways data is absent; an empty
// list when the tracker isn't in the dataset.
func pathwayFrom(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if d.Paths() == nil {
			jsonError(w, "pathways_data_missing", http.StatusNotFound)
			return
		}
		id := strings.TrimSpace(r.URL.Query().Get("tracker"))
		if id == "" {
			jsonError(w, "tracker is required", http.StatusBadRequest)
			return
		}
		users := mapUserTrackers(d)
		owned := map[string]bool{}
		for _, u := range users {
			owned[u.PathwayName] = true
		}
		routes := []pathways.Step{}
		for _, u := range users {
			if u.TrackerID != id {
				continue
			}
			groupsFor, inviteReqsFor := defLookups(d)
			routes = pathways.DirectRoutesFrom(pathData(d), u, owned, groupsFor, inviteReqsFor)
			break
		}
		jsonOK(w, map[string]any{"source": d.Paths().Source, "routes": routes})
	}
}

// targetEntry is one selectable target tracker.
type targetEntry struct {
	Name    string `json:"name"`
	Abbr    string `json:"abbr,omitempty"`
	DefKey  string `json:"def_key,omitempty"` // matched Yata def
	IsMine  bool   `json:"is_mine"`           // user already has it
	Inbound int    `json:"inbound"`           // number of active routes in
	// ReqsMet: the user meets ALL listed requirements on at least one active
	// direct route in (live stats vs community data — never a guarantee).
	ReqsMet bool `json:"reqs_met,omitempty"`
}

// defLookups builds the def-resolution callbacks the pathways engine needs.
// Each pair memoises by name, so build a fresh pair per request to see newly
// fetched ladders. The maps are unguarded: the engine calls from one goroutine.
func defLookups(d *Deps) (func(string) []defs.GroupDef, func(string) *defs.InviteReqs) {
	type match struct {
		td defs.TrackerDef
		ok bool
	}
	matches := map[string]match{}
	lookup := func(name string) (defs.TrackerDef, bool) {
		m, seen := matches[name]
		if !seen {
			m.td, m.ok = matchDef(d.Reg, d.Paths(), name)
			matches[name] = m
		}
		return m.td, m.ok
	}
	groups := map[string][]defs.GroupDef{}
	groupsFor := func(name string) []defs.GroupDef {
		if g, seen := groups[name]; seen {
			return g
		}
		var g []defs.GroupDef
		if td, ok := lookup(name); ok {
			// groupsForDef, not td.Groups: the ladders the pathway engine asks
			// for are always the user's OWN trackers (the class you hold on the
			// site you are coming from), so a platform-served ladder is
			// available for exactly the cases this is called with.
			g = groupsForDef(d, td)
		}
		groups[name] = g
		return g
	}
	inviteReqsFor := func(name string) *defs.InviteReqs {
		if td, ok := lookup(name); ok {
			return td.InviteRequirements
		}
		return nil
	}
	return groupsFor, inviteReqsFor
}

// pathwayReadiness bundles the pathway evaluation both pathwayTargets and the
// weekly digest (digest.go's readyPathwayTargetNames) need: which pathway
// target names are already the user's own trackers, and which are
// requirements-met on at least one active direct route (live stats, first
// hop only — see pathways.ReadyTargets). Factored out so the digest doesn't
// re-derive mapUserTrackers/defLookups/ReadyTargets from scratch.
func pathwayReadiness(d *Deps) (mine, ready map[string]bool) {
	users := mapUserTrackers(d)
	mine = map[string]bool{}
	for _, u := range users {
		mine[u.PathwayName] = true
	}
	groupsFor, inviteReqsFor := defLookups(d)
	ready = pathways.ReadyTargets(pathData(d), users, groupsFor, inviteReqsFor)
	return mine, ready
}

// GET /api/pathways/targets — every tracker in the dataset (the UI's target
// dropdown), plus the dataset attribution for the disclosure banner.
func pathwayTargets(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if d.Paths() == nil {
			jsonError(w, "pathways_data_missing", http.StatusNotFound)
			return
		}
		mine, ready := pathwayReadiness(d)
		paths := pathData(d)
		out := make([]targetEntry, 0, len(paths.Names()))
		for _, name := range paths.Names() {
			e := targetEntry{
				Name: name, Abbr: d.Paths().Abbr[name], IsMine: mine[name],
				ReqsMet: ready[name] && !mine[name],
			}
			if td, ok := matchDef(d.Reg, d.Paths(), name); ok {
				e.DefKey = td.Key
			}
			for _, rt := range paths.To(name) {
				if rt.Active {
					e.Inbound++
				}
			}
			out = append(out, e)
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
		jsonOK(w, map[string]any{
			"source":  d.Paths().Source,
			"targets": out,
		})
	}
}

// GET /api/pathways/paths?target=Aither — ranked paths from the user's
// trackers to the target, with live-stat requirement evaluation on the
// first hop.
func pathwayPaths(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if d.Paths() == nil {
			jsonError(w, "pathways_data_missing", http.StatusNotFound)
			return
		}
		target := strings.TrimSpace(r.URL.Query().Get("target"))
		if target == "" {
			jsonError(w, "target is required", http.StatusBadRequest)
			return
		}
		users := mapUserTrackers(d)
		groupsFor, inviteReqsFor := defLookups(d)
		jsonOK(w, pathways.FindPaths(pathData(d), users, target, groupsFor, inviteReqsFor))
	}
}

// matchDef maps a pathway tracker name to a Yata def: by def name, def
// key, or the dataset's abbreviation, case-insensitively.
func matchDef(reg *defs.Registry, p *pathways.Data, name string) (defs.TrackerDef, bool) {
	abbr := p.Abbr[name]
	for _, td := range reg.Trackers() {
		if strings.EqualFold(td.Name, name) || strings.EqualFold(td.Key, name) ||
			(abbr != "" && strings.EqualFold(td.Abbr, abbr)) {
			return td, true
		}
	}
	return defs.TrackerDef{}, false
}

// pathData is the pathways dataset without the trackers that have opted out;
// nil when it isn't loaded. Whatever is shown reads its routes through this.
func pathData(d *Deps) *pathways.Data {
	gone := optedOutNames(d)
	if len(gone) == 0 {
		return d.Paths()
	}
	return d.Paths().Without(gone)
}

// optedOutNames is the dataset's names for the trackers that have opted out,
// found by the opt-out's own name and address and by what the user's is called.
func optedOutNames(d *Deps) []string {
	entries := d.Reg.OptOuts()
	if len(entries) == 0 || d.Paths() == nil {
		return nil
	}
	var gone []models.Tracker
	for _, e := range entries {
		gone = append(gone, models.Tracker{Name: e.Name, URL: "https://" + e.Host})
	}
	for _, t := range d.Cfg.Trackers() {
		if optedOut(d, t) {
			gone = append(gone, t)
		}
	}
	index := pathwayNameIndex(d.Paths())
	var out []string
	for _, t := range gone {
		if name := pathwayNameFor(d, t, index); name != "" {
			out = append(out, name)
		}
	}
	return out
}

// pathwayNameIndex maps every name and abbreviation in the dataset, lowercased,
// to its name there (see pathwayNameFor).
func pathwayNameIndex(p *pathways.Data) map[string]string {
	index := map[string]string{}
	for _, n := range p.Names() {
		index[strings.ToLower(n)] = n
		if a := p.Abbr[n]; a != "" {
			index[strings.ToLower(a)] = n
		}
	}
	return index
}

// mapUserTrackers converts the user's trackers into pathway inputs:
// pathway-name mapping + current stats + growth rates from 7-day history.
// Disabled trackers are included only when Settings.PathwaysIncludeDisabled
// is on, and then always as stats-unknown (see below). A tracker that has shut
// down is never included: nobody can be invited from it.
func mapUserTrackers(d *Deps) []pathways.UserTracker {
	var out []pathways.UserTracker
	nameIndex := pathwayNameIndex(d.Paths())
	includeDisabled := d.Cfg.Settings().PathwaysIncludeDisabled

	for _, t := range shownTrackers(d) {
		if _, retired := d.Reg.Retired(t.URL); retired || (!t.Enabled && !includeDisabled) {
			continue
		}
		pname := pathwayNameFor(d, t, nameIndex)
		if pname == "" {
			continue // tracker not in the pathway dataset
		}

		// A disabled tracker isn't being refreshed, so any stored stats are
		// frozen at whatever they were when it was switched off. Evaluating
		// against those could claim a requirement is met long after it stopped
		// being true, so it contributes NO stats at all — the routes are real,
		// the progress simply isn't measurable.
		if !t.Enabled {
			out = append(out, pathways.UserTracker{
				TrackerID:   t.ID,
				PathwayName: pname,
				Stats:       statsFromMerged(nil),
				Disabled:    true,
			})
			continue
		}

		merged, err := d.Stats.Merged(t.ID)
		if err != nil {
			continue
		}
		u := pathways.UserTracker{
			TrackerID:   t.ID,
			PathwayName: pname,
			Stats:       statsFromMerged(merged),
			Rates:       pathwayRates(d.Stats.GrowthRates(t.ID)),
		}
		out = append(out, u)
	}
	return out
}

// pathwayRates maps GrowthRates to pathway rates. Shared with refreshCycle,
// whose patched entries must match mapUserTrackers exactly.
func pathwayRates(gr map[string]float64) pathways.Rates {
	return pathways.Rates{
		UploadGiB:        gr["uploaded"],
		DownloadGiB:      gr["downloaded"],
		TotalTransferGiB: gr["total_transfer"],
		SeedSizeGiB:      gr["seed_size"],
		Bonus:            gr["bonus_points"],
	}
}

// pathwayNameFor resolves a configured tracker to its name in the pathway
// dataset ("" = not in the dataset). The def is preferred, but trackers
// imported from Prowlarr/Jackett often have no def at all — those are still
// real memberships with real routes, so fall back to the tracker's own name,
// its abbreviation, and finally its URL's host label ("aither.cc" → aither).
func pathwayNameFor(d *Deps, t models.Tracker, nameIndex map[string]string) string {
	lookup := func(candidate string) string {
		if candidate == "" {
			return ""
		}
		return nameIndex[strings.ToLower(strings.TrimSpace(candidate))]
	}
	if td, ok := d.Reg.TrackerByURL(t.URL); ok {
		for _, candidate := range []string{td.Name, td.Key, td.Abbr} {
			if n := lookup(candidate); n != "" {
				return n
			}
		}
	}
	// Config trackers carry no abbreviation of their own (that comes from the
	// def, which by definition is missing here) — the display name is it.
	if n := lookup(t.Name); n != "" {
		return n
	}
	// Host label: strip the public suffix ("lst.gg" → "lst"). Only the first
	// label is used, so "tracker.example.org" tries "tracker".
	if host := normalizeHost(hostOfURL(t.URL)); host != "" {
		if label, _, found := strings.Cut(host, "."); found || label != "" {
			if n := lookup(label); n != "" {
				return n
			}
		}
	}
	return ""
}

// statsFromMerged extracts the numbers the engine needs (-1 = unknown).
func statsFromMerged(m models.MergedStats) pathways.Stats {
	s := pathways.Stats{AgeDays: -1, UploadedGiB: -1, RealUploadedGiB: -1, DownloadedGiB: -1, Ratio: -1, SeedSizeGiB: -1, AvgSeedSec: -1, TotalSeedSec: -1, Uploads: -1, Adoptions: -1, BonusPoints: -1}
	str := func(f string) string { return mergedFieldString(m, f) }
	s.Group = str("group")
	num := func(f string) float64 {
		v, ok := m[f]
		if !ok {
			return -1
		}
		switch n := v.Value.(type) {
		case float64:
			return n
		case string:
			if n == "" {
				return -1
			}
			return parse.AnyFloat(n)
		}
		return -1
	}
	if g := parse.SizeToGiB(str("uploaded")); g != nil {
		s.UploadedGiB = *g
	}
	if g := parse.SizeToGiB(str("downloaded")); g != nil {
		s.DownloadedGiB = *g
	}
	if g := parse.SizeToGiB(str("seed_size")); g != nil {
		s.SeedSizeGiB = *g
	}
	if g := parse.SizeToGiB(str("real_uploaded")); g != nil {
		s.RealUploadedGiB = *g
	}
	if v := num("ratio"); v >= 0 {
		s.Ratio = v
	}
	if v := num("uploads_approved"); v >= 0 {
		s.Uploads = v
	}
	if v := num("adoptions"); v >= 0 {
		s.Adoptions = v
	}
	if v := num("bonus_points"); v >= 0 {
		s.BonusPoints = v
	}
	if sec := parse.SeedTimeToSeconds(str("avg_seed_time")); sec != nil {
		s.AvgSeedSec = *sec
		s.AvgSeedEstimated = m.Estimated("avg_seed_time")
	}
	if sec := parse.SeedTimeToSeconds(str("total_seedtime")); sec != nil {
		s.TotalSeedSec = *sec
	}
	s.Counts = make(map[string]float64, len(m))
	for field := range m {
		if v, ok := parseCleanFloat(mergedFieldString(m, field)); ok && !math.IsNaN(v) {
			s.Counts[field] = v
		}
	}
	if jd := str("join_date"); jd != "" {
		if t, err := time.Parse("2006-01-02", jd); err == nil {
			s.AgeDays = time.Since(t).Hours() / 24
		}
	}
	return s
}
