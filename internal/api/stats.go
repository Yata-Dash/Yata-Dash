package api

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"net/http"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Yata-Dash/Yata-Dash/internal/defs"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/notify"
	"github.com/Yata-Dash/Yata-Dash/internal/pathways"
	"github.com/Yata-Dash/Yata-Dash/internal/scrape"
	"github.com/Yata-Dash/Yata-Dash/internal/stats"
	"github.com/Yata-Dash/Yata-Dash/internal/store"
)

func registerStats(r chi.Router, d *Deps) {
	// The GETs answer from what is stored. Only the POSTs contact trackers,
	// and a POST a browser marks as cross-site is refused (blockCrossSite).
	r.Get("/stats", storedBulkStats(d))
	r.Get("/stats/{id}", storedSingleStats(d))
	r.Post("/stats/refresh", bulkRefresh(d))
	r.Post("/stats/{id}/refresh", singleRefresh(d))
}

// refreshTracker fetches fresh API data for one tracker, persists it to the
// API layer, and returns the merged view. On API failure it falls back to a
// profile scrape for the main stats, only where the scrape policy allows one;
// that scrape is rate-limited and logged like any other.
//
// It runs in goroutines for bulk refresh: read config through the manager,
// never by reloading the file.
//
// force=true (a Refresh, a Retry, a saved key) always hits the API.
// force=false is the background loop, which goes through the min-age guard
// below, so it skips a tracker that a Refresh has just fetched.
func refreshTracker(d *Deps, t models.Tracker, force bool) models.TrackerStatsResponse {
	return refreshTrackerInCycle(d, t, force, nil)
}

// storedStats fills resp from what is already stored, without contacting the
// tracker: the merged fields, when the API layer was last written, and the
// growth rates if withRates. A tracker that has shut down gets no rates, which
// would give ETAs for numbers that no longer move. It reports whether the
// fields could be read.
func storedStats(d *Deps, trackerID string, resp *models.TrackerStatsResponse, withRates bool) bool {
	resp.APIUpdatedAt = d.Stats.LayerUpdatedAt(trackerID, models.SourceAPI)
	merged, err := d.Stats.Merged(trackerID)
	if err != nil {
		return false
	}
	resp.Fields = merged
	if withRates {
		if r := d.Stats.GrowthRates(trackerID); len(r) > 0 {
			resp.Rates = r
		}
	}
	return true
}

// uncontactedStats fills resp for a tracker Yata never contacts, and reports
// whether t is one:
//   - opted out: its operator asked not to be supported, so no fetch and no
//     scrape, and nothing stored is returned (see optedOut).
//   - shut down: there is nothing to refresh, and no failure is recorded,
//     since a site that is gone is not an outage. Nothing was contacted, so
//     there is no fetch time; the API layer's time says how old the data is.
//
// The second gets no growth rates, which would give ETAs for numbers that no
// longer move.
func uncontactedStats(d *Deps, t models.Tracker, resp *models.TrackerStatsResponse) bool {
	if optedOut(d, t) {
		resp.ErrorKind, resp.Error = "opted_out", "opted_out"
		return true
	}
	if spec, retired := d.Reg.Retired(t.URL); retired {
		storedStats(d, t.ID, resp, false)
		resp.OK = true
		resp.Retired, resp.RetiredDate, resp.RetiredNote = true, spec.Date, spec.Note
		resp.FetchedAt = 0
		return true
	}
	return false
}

// refreshTrackerInCycle is refreshTracker within a multi-tracker pass; cyc
// (nil for a lone refresh) holds what the pass shares.
func refreshTrackerInCycle(d *Deps, t models.Tracker, force bool, cyc *refreshCycle) models.TrackerStatsResponse {
	resp := models.TrackerStatsResponse{
		TrackerID: t.ID,
		FetchedAt: time.Now().Unix(),
	}

	// Checked on every refresh, not only when the tracker is added: a tracker
	// can be opted out or shut down after it was configured. Neither gets an
	// alert evaluation, so neither ever fires a "tracker down" alert.
	logOptOutTransition(d, t, optedOut(d, t))
	if uncontactedStats(d, t, &resp) {
		return resp
	}

	// A manual tracker is never contacted: its stats are the manual layer,
	// written when the user saves them. It skips the normal path, which would
	// record a connection and an API time for a request never sent. Its
	// history is recorded on save (syncManualLayer), not here, so the rates
	// see only real changes.
	if d.Reg.APIKind(t.URL, t.Type) == "none" && t.Type == models.TypeManual {
		// Nothing was fetched; 0 is how the page shows "never".
		resp.FetchedAt = 0
		clearStaleLayers(d, t.ID, manualStaleSources(d, t)...)
		resp.OK = storedStats(d, t.ID, &resp, true)
		resp.ManualEntry = true
		return resp
	}

	// Held from the guard to the last record, else concurrent callers all pass
	// the guard, all fetch, and one promotion fires twice. Forced refreshes
	// take it too, so they read the group the previous refresh stored.
	mu := lockRefresh(t.ID)
	defer mu.Unlock()
	if removed(d, t.ID) {
		resp.ErrorKind, resp.Error = "removed", "removed"
		return resp
	}

	// No API at all (scrape-only, "unknown" and placeholder types): the fetcher
	// returns an empty map without sending anything, so treating that as a
	// successful fetch would record a connection that never happened — the same
	// dishonesty the manual branch avoids. The stats are whatever the other
	// layers (scrape, qui, manual) hold; there is no fetch time to report.
	noAPI := d.Reg.APIKind(t.URL, t.Type) == "none"
	if noAPI {
		resp.FetchedAt = 0
	}

	// Min-age guard: serve stored stats and the last attempt's outcome (failures
	// count too, so a down tracker isn't re-hit per poll). Bypassed when forced
	// or when the connection settings changed, so a corrected key is tried at once.
	// A no-API tracker is gated on its last pass instead, so open dashboards
	// coalesce the same way without it ever claiming a fetch.
	conn := connFingerprint(t)
	if !force && noAPI {
		if v, ok := lastPassAt.Load(t.ID); ok && v.(passAttempt).conn == conn && time.Since(v.(passAttempt).at) < autoRefreshMinAge(d) {
			resp.OK = storedStats(d, t.ID, &resp, true)
			return resp
		}
	}
	if !force && !noAPI {
		if v, ok := lastFetchAt.Load(t.ID); ok {
			last := v.(fetchAttempt)
			if last.conn == conn && time.Since(last.at) < autoRefreshMinAge(d) {
				resp.ErrorKind, resp.Error = last.errKind, last.err
				if storedStats(d, t.ID, &resp, true) {
					resp.OK = last.errKind == ""
					resp.FetchedAt = last.at.Unix()
				}
				return resp
			}
		}
	}

	// Capture the group before this fetch so we can record a promotion/demotion
	// event if it changes. Read from stored state (not memory) so it survives
	// restarts and only fires on a real transition.
	oldGroup := mergedString(d, t.ID, "group")

	if noAPI {
		// A tracker moved to a no-API type keeps whatever API layer its old type
		// stored, and the merge would keep showing those numbers as API values.
		// Clear it once; nothing is recorded, since nothing was contacted.
		clearStaleLayers(d, t.ID, models.SourceAPI)
		lastPassAt.Store(t.ID, passAttempt{at: time.Now(), conn: conn})
		resp.OK = true
	} else {
		fetchAPI(d, t, conn, &resp)
	}
	// From here on a removal waits, so history, the group change and alerts
	// are recorded while the tracker still exists, or not at all. Removed
	// while it fetched, the store refused what came back.
	release, ok := whileExists(d, t.ID)
	if !ok {
		resp.OK = false
		resp.ErrorKind, resp.Error = "removed", "removed"
		return resp
	}
	defer release()

	merged, err := d.Stats.Merged(t.ID)
	if err == nil {
		resp.Fields = merged
		if resp.OK && (!noAPI || hasNewLayerData(d, t.ID, merged)) {
			_ = d.Stats.RecordHistory(t.ID, merged)
			if noAPI {
				noAPIRecorded.Store(t.ID, stats.NumericSnapshot(merged))
			}
		}
		// Growth rates (daily-rollup average) for target/promotion ETAs.
		if r := d.Stats.GrowthRates(t.ID); len(r) > 0 {
			resp.Rates = r
		}
	} else if resp.Error == "" {
		resp.OK = false
		resp.Error = "store_error"
	}

	// Standing-guard trend signals for this pass — built once (cheap no-op
	// with zero alert rules, see buildTrendContext) and threaded through every
	// evaluation call below, so a mixed rule like "promoted AND ratio < 1"
	// sees the same numbers whether it fires from the event path or the poll.
	var trends notify.TrendContext
	if d.Alerts != nil {
		trends = buildTrendContext(d, t, resp.Fields, resp.Rates)
	}
	if err == nil && resp.OK {
		recordGroupChange(d, t, resp.Fields, oldGroup, mergedFieldString(resp.Fields, "group"), trends)
	}

	// Alert evaluation — fires webhooks on rising-edge rule matches. Runs on
	// every refresh path (frontend poll, single, or the background loop);
	// edge-triggering + per-tracker priming keep it from spamming.
	if d.Alerts != nil {
		// Reachable is about the tracker: one that answered when its stats
		// then couldn't be stored is not down.
		reachable := resp.OK || resp.ErrorKind == "store_error"
		if isPreflightKind(resp.ErrorKind) {
			// Nothing was sent, so this says nothing new about it: a missing key
			// is neither an outage nor the end of one.
			reachable = !lastSeenDown(d, t.ID)
		}
		d.Alerts.Evaluate(labelled(d, t), resp.Fields, reachable, trends)
		// Target-met events need fresh data to mean anything — a failed
		// refresh serves the last stored fields, which would just re-diff the
		// same values against themselves.
		if resp.OK {
			evaluateTrackerTargets(d, t, resp.Fields, trends)
			evaluateTrackerPins(d, t, resp.Fields, resp.Rates, trends, cyc)
		}
	}
	return resp
}

// fetchAPI is refreshTracker's API contact for a tracker that has an API:
// fetch, persist the layer, and record the outcome (the min-age guard,
// connection health, the Trackers table's status column, the timeline). On
// failure it falls back to a policy-respecting profile scrape.
func fetchAPI(d *Deps, t models.Tracker, conn string, resp *models.TrackerStatsResponse) {
	data, ferr := d.Fetch.Fetch(t)
	// The Trackers table's status column: this fetch is as much an answer as
	// a Test would be.
	kind, n := "", len(data)
	if ferr != nil {
		kind = ferr.Kind
		recordRefreshCheck(d, t.ID, "api", kind, n)
	}
	if ferr == nil {
		// The tracker answered, so the gate, the log and Connection Health
		// record a success either way. Failing to store the answer is Yata's
		// fault, not the tracker's: it is reported as store_error rather than
		// OK, so the card doesn't present the stored stats as fresh, and the
		// gate repeats that until the next fetch.
		attempt := fetchAttempt{at: time.Now(), conn: conn}
		if err := d.Stats.SaveAPI(t.ID, data); err != nil {
			if gone(err) {
				// Removed while it fetched: nothing more to do for it, and in
				// particular no further request (a group ladder) to send.
				return
			}
			d.logErrorf("fetch: %s (%s) answered, but its stats could not be saved: %v", trackerLabel(d, t), t.ID, err)
			resp.ErrorKind, resp.Error = "store_error", "store_error"
			attempt.errKind, attempt.err = resp.ErrorKind, resp.Error
		} else {
			resp.OK = true
		}
		recordRefreshCheck(d, t.ID, "api", resp.ErrorKind, n)
		lastFetchAt.Store(t.ID, attempt) // gate future non-forced fetches
		logFetchTransition(d, t, "")
		recordConnection(d, t, "api", "")
		// Keeps hand-written capability declarations honest — reports only,
		// never alters what was stored.
		checkCapabilityDrift(d, t, data)

		// The tracker's own group ladder, where the platform serves one — the
		// ranks and thresholds Yata measures against then come from the site
		// instead of from a copy frozen into a def at build time. Cheap no-op
		// for every type that doesn't, and best-effort: see
		// maybeRefreshGroupLadder.
		group, _ := data["group"].(string)
		maybeRefreshGroupLadder(d, t, group)

		// Auto-save username/join date the first time the API reveals them.
		if u, ok := data["username"].(string); ok && u != "" && t.Username == "" {
			if err := d.Cfg.UpdateTracker(t.ID, func(tr *models.Tracker) { tr.Username = u }); err != nil {
				d.logWarnf("fetch: could not save the username for %s (%s): %v", trackerLabel(d, t), t.ID, err)
			}
		}
	} else {
		resp.ErrorKind = ferr.Kind
		resp.Error = ferr.Error()
		// A pre-flight failure sent nothing, so it clears the guard rather than
		// gate, or an earlier success would keep reporting this tracker as fine.
		if isPreflightKind(ferr.Kind) {
			lastFetchAt.Delete(t.ID)
		} else {
			lastFetchAt.Store(t.ID, fetchAttempt{at: time.Now(), conn: conn, errKind: ferr.Kind, err: resp.Error})
		}
		logFetchTransition(d, t, ferr.Kind)
		recordConnection(d, t, "api", ferr.Kind)
		// API failed — try a policy-respecting scrape fallback for main stats.
		tryScrapeFallback(d, t)
	}

	// Read AFTER the fetch above, so a success this pass is reflected.
	resp.APIUpdatedAt = d.Stats.LayerUpdatedAt(t.ID, models.SourceAPI)
}

// hasNewLayerData reports whether a tracker with no API has had a scrape or qui
// update stored since its newest history point. Its refresh fetches nothing,
// so recording on every pass would restamp the same scraped values as new
// points (on a headless instance, where nothing scrapes, forever) and flatten
// the growth rates, the same trap manual trackers had.
//
// Timestamps are whole seconds, so a scrape landing in the same second as the
// last point looks old; a value differing from what was last recorded still
// marks it as new.
func hasNewLayerData(d *Deps, trackerID string, merged models.MergedStats) bool {
	last, err := d.DB.LatestHistoryAt(trackerID)
	if err != nil {
		return false
	}
	for _, src := range []models.Source{models.SourceScrape, models.SourceQUI} {
		if d.Stats.LayerUpdatedAt(trackerID, src) > last {
			return true
		}
	}
	if v, ok := noAPIRecorded.Load(trackerID); ok {
		return !maps.Equal(v.(map[string]float64), stats.NumericSnapshot(merged))
	}
	return false
}

// noAPIRecorded holds the values last recorded for each no-API tracker (see
// hasNewLayerData). In memory only: after a restart the timestamp check alone
// applies until the next point is recorded.
var noAPIRecorded sync.Map // trackerID -> map[string]float64

// manualStaleSources are the layers a hand-kept tracker can't be producing:
// always the API, and the scrape layer unless its definitions still allow a
// scrape (the manual type never does; a site's own def could), so a real
// scrape is never wiped by the refresh.
func manualStaleSources(d *Deps, t models.Tracker) []models.Source {
	out := []models.Source{models.SourceAPI}
	if rs := d.Reg.ResolveScrape(t.URL, t.Type); rs.SkipHTMLScrape || rs.DisableScraping {
		out = append(out, models.SourceScrape)
	}
	return out
}

// clearStaleLayers empties layers a tracker's current type can't produce, left
// by an earlier type: an API layer once it has no API, and a scrape layer too
// once it is hand-kept. Clearing the API layer also drops its refresh guard,
// so a return to the old settings fetches at once instead of reporting the
// cleared layer as fresh. Nothing is recorded: no tracker was contacted.
func clearStaleLayers(d *Deps, trackerID string, sources ...models.Source) {
	for _, src := range sources {
		if d.Stats.LayerUpdatedAt(trackerID, src) == 0 {
			continue
		}
		switch src {
		case models.SourceAPI:
			_ = d.Stats.SaveAPI(trackerID, map[string]any{})
			lastFetchAt.Delete(trackerID)
		case models.SourceScrape:
			_ = d.Stats.SaveScrape(trackerID, map[string]any{})
		}
	}
}

// mergedFieldString reads one merged field as a trimmed string ("" if absent),
// from a map already in hand (no extra query). A number reads as its plain
// digits: many APIs report counts, ratios and seed times as numbers, and
// anything that took those for absent saw the stat as unreported.
func mergedFieldString(merged models.MergedStats, field string) string {
	switch v := merged[field].Value.(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case int:
		return strconv.Itoa(v)
	}
	return ""
}

// groupChangeLocks serialises the group-change check and insert per tracker.
var groupChangeLocks sync.Map // trackerID -> *sync.Mutex

// addGroupChangeEvent records detail unless it is already the latest group
// change, reporting whether this call is the one that recorded it.
func addGroupChangeEvent(d *Deps, t models.Tracker, detail string) bool {
	m, _ := groupChangeLocks.LoadOrStore(t.ID, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	if last, err := d.DB.LatestEventDetail(t.ID, "group_change"); err == nil && last == detail {
		return false
	}
	if err := d.DB.AddEvent(t.ID, time.Now().UTC(), "group_change", detail); err != nil {
		return true // as before: a failed insert still lets the alert through
	}
	d.logInfof("event: %s (%s) group change — %s", trackerLabel(d, t), t.ID, detail)
	return true
}

// recordGroupChange writes a group_change event when a tracker's group moves
// between two known values (a promotion or demotion), and — when the def's
// group ladder can classify the direction — fires the matching promoted/
// demoted alert event. Styled badges etc. still classify direction
// independently client-side from the same ordered group defs. Only real
// transitions are recorded: both ends non-empty and different, and not an
// exact repeat of the last recorded change.
func recordGroupChange(d *Deps, t models.Tracker, merged models.MergedStats, oldGroup, newGroup string, trends notify.TrendContext) {
	oldGroup, newGroup = strings.TrimSpace(oldGroup), strings.TrimSpace(newGroup)
	if oldGroup == "" || newGroup == "" || strings.EqualFold(oldGroup, newGroup) {
		return
	}
	detail := oldGroup + "→" + newGroup
	// A refresh and a scrape can both bring the same change at once; they hold
	// different locks, so the check and the insert share one of their own, and
	// only the caller that records the change goes on to alert on it.
	if !addGroupChangeEvent(d, t, detail) {
		return
	}

	if d.Alerts == nil {
		return
	}
	td, ok := d.Reg.TrackerByURL(t.URL)
	if !ok {
		return
	}
	ladder := groupsFor(d, td, t.ID)
	step := defs.RankStep(ladder, oldGroup, newGroup)
	if step == 0 {
		// Unranked, the same rung, or a move between tracks (a rank staff
		// give) — the neutral "group changed" rule still catches this.
		return
	}
	if step > 0 {
		d.Alerts.EvaluateEvent(labelled(d, t), merged, notify.EventContext{Kind: "promoted", Detail: "promoted: " + oldGroup + " → " + newGroup}, trends)
	} else {
		d.Alerts.EvaluateEvent(labelled(d, t), merged, notify.EventContext{Kind: "demoted", Detail: "demoted: " + oldGroup + " → " + newGroup}, trends)
	}
}

// evaluateTrackerTargets computes the tracker's current target rows (base
// targets + its target group's min_counts/any_of, see targeteval.go) and
// feeds them to the alert engine's per-row edge tracker, which fires a
// target_met event for each row crossing unmet→met. A targetless tracker
// still gets an empty pass so the engine forgets old rows; a re-added target
// must prime, not fire on a stale "unmet".
func evaluateTrackerTargets(d *Deps, t models.Tracker, merged models.MergedStats, trends notify.TrendContext) {
	if len(t.Targets) == 0 && t.TargetGroup == "" {
		d.Alerts.EvaluateTargets(labelled(d, t), merged, nil, 0, 0, trends)
		return
	}
	var groups []defs.GroupDef
	if td, ok := d.Reg.TrackerByURL(t.URL); ok {
		groups = groupsFor(d, td, t.ID)
	}
	rows, met, total := evaluateTargetRows(t, merged, groups)
	d.Alerts.EvaluateTargets(labelled(d, t), merged, rows, met, total, trends)
}

// evaluateTrackerPins re-measures every pinned path and hands the engine one
// row per pin, so a pin whose next hop just became fully met fires
// pathway_ready. All pins go in every time — the engine only diffs the ones
// measured from THIS tracker (that is whose numbers just moved) and uses the
// rest to know what is still pinned. Nothing to do when nothing is pinned,
// which is the common case and skips the user-tracker mapping entirely.
// rates and cyc feed refreshCycle.pinUsers.
func evaluateTrackerPins(d *Deps, t models.Tracker, merged models.MergedStats, rates map[string]float64, trends notify.TrendContext, cyc *refreshCycle) {
	pins := d.Cfg.Settings().PathwayPins
	rows := make([]notify.PinRow, 0, len(pins))
	if len(pins) == 0 || d.Paths() == nil {
		// Only what is still pinned, so the engine forgets the rest: a pin removed
		// and later re-pinned must prime afresh, not inherit a state from before.
		for _, pin := range pins {
			rows = append(rows, notify.PinRow{Key: pinKey(pin.Hops), Unknown: true})
		}
		d.Alerts.EvaluatePins(labelled(d, t), merged, rows, trends)
		return
	}
	users := cyc.pinUsers(d, t, merged, rates)
	groupsFor, inviteReqsFor := defLookups(d)
	paths := pathData(d)
	for _, pin := range pins {
		r := pathways.EvalPin(paths, pin.Hops, users, groupsFor, inviteReqsFor)
		if r.State == pathways.PinInactive || r.State == pathways.PinMissing {
			// The data can bring the route back, so this isn't an unpinning.
			rows = append(rows, notify.PinRow{Key: pinKey(pin.Hops), Unknown: true})
			continue
		}
		if r.State != pathways.PinOK || len(r.Steps) == 0 {
			continue
		}
		open := r.Steps[0]
		rows = append(rows, notify.PinRow{
			Key:       pinKey(pin.Hops),
			Label:     "path to " + r.Destination + ", " + open.From + " → " + open.To,
			TrackerID: r.StartTrackerID,
			Ready:     !r.StartDisabled && open.ETADays == 0 && !open.HasUnknown,
		})
	}
	d.Alerts.EvaluatePins(labelled(d, t), merged, rows, trends)
}

// pinKey is a pinned path's identity in the alert engine.
func pinKey(hops []string) string { return strings.Join(hops, " → ") }

// refreshCycle is state shared by one refresh pass (RunRefreshCycle or a bulk
// /api/stats request). nil is a lone refresh.
type refreshCycle struct {
	mu    sync.Mutex
	built bool
	users []pathways.UserTracker
}

// pinUsers returns mapUserTrackers for pin evaluation after t's refresh. Built
// once per pass and patched per tracker, since rebuilding per tracker costs N²
// store reads; within a pass only the refreshed tracker's stats move.
func (c *refreshCycle) pinUsers(d *Deps, t models.Tracker, merged models.MergedStats, rates map[string]float64) []pathways.UserTracker {
	if c == nil {
		return mapUserTrackers(d)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.built {
		c.users = mapUserTrackers(d)
		c.built = true
	} else {
		for i := range c.users {
			// Disabled entries carry no stats; guards a mid-pass toggle.
			if c.users[i].TrackerID == t.ID && !c.users[i].Disabled {
				c.users[i].Stats = statsFromMerged(merged)
				c.users[i].Rates = pathwayRates(rates)
			}
		}
	}
	// A copy, as bulk refreshes run concurrently and patch the shared slice.
	return slices.Clone(c.users)
}

// RefreshFloorMinutes is the lowest the automatic API-refresh interval can be
// set to. The manual refresh button and Tracker Test bypass the interval
// entirely; this floor only bounds the unattended background cadence.
const RefreshFloorMinutes = 15

// RefreshInterval is how often the server refreshes every tracker: the
// setting, 30 minutes when it is unset, and never under the floor.
func RefreshInterval(s models.Settings) time.Duration {
	iv := s.RefreshIntervalMinutes
	if iv <= 0 {
		iv = 30
	}
	return time.Duration(max(iv, RefreshFloorMinutes)) * time.Minute
}

// lastFetchAt records each tracker's last API attempt that reached it, for the
// min-age guard. In memory only; access only under the tracker's refresh lock.
var lastFetchAt sync.Map // trackerID -> fetchAttempt

// lastPassAt is lastFetchAt's counterpart for trackers with no API: when
// refreshTracker last ran for them. Kept apart so lastFetchAt only ever means
// a real fetch attempt.
var lastPassAt sync.Map // trackerID -> passAttempt

// passAttempt is one no-API refresh pass, keyed to the connection settings it
// ran with so a type change is never served from the old pass.
type passAttempt struct {
	at   time.Time
	conn string
}

// fetchAttempt is one lastFetchAt entry; errKind/err are "" on success. conn
// ties it to the settings used, so it never gates a refresh with edited ones.
type fetchAttempt struct {
	at           time.Time
	conn         string
	errKind, err string
}

// connFingerprint digests the settings an API fetch depends on, so the guard
// holds no copy of the key or cookie.
func connFingerprint(t models.Tracker) string {
	h := sha256.New()
	for _, s := range []string{t.URL, t.Type, t.APIKey, t.SessionCookie} {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// removed reports whether a tracker has been removed since the caller read it.
// A refresh or scrape that waited for its lock checks it before contacting
// the tracker; what one already under way brings back, the store refuses
// (store.ErrTrackerGone).
func removed(d *Deps, id string) bool {
	_, ok := d.Cfg.Tracker(id)
	return !ok
}

// removals orders the step where a refresh or scrape records a group change
// and evaluates alerts, or a new alert rule is checked against a tracker,
// against removing a tracker: that step holds it shared, a removal
// exclusively. It is short — no request to the tracker is made under it, and
// webhooks are sent after — so a removal never waits on a slow tracker. Take
// it before the alert engine's lock, never twice in one goroutine.
var removals sync.RWMutex

// whileExists holds off removals until release is called, if the tracker
// still exists.
func whileExists(d *Deps, id string) (release func(), ok bool) {
	removals.RLock()
	if removed(d, id) {
		removals.RUnlock()
		return nil, false
	}
	return removals.RUnlock, true
}

// gone reports whether a store error only means the tracker was removed while
// the caller ran: expected, and not worth an error in the log.
func gone(err error) bool { return errors.Is(err, store.ErrTrackerGone) }

// refreshLocks serialises refreshTracker per tracker (see where it is taken).
var refreshLocks sync.Map // trackerID → *sync.Mutex

func lockRefresh(trackerID string) *sync.Mutex {
	m, _ := refreshLocks.LoadOrStore(trackerID, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu
}

// autoRefreshMinAge is the guard window: 90% of the refresh interval, so the
// scheduled pass still runs while a page polling off-phase is skipped.
func autoRefreshMinAge(d *Deps) time.Duration {
	return RefreshInterval(d.Cfg.Settings()) * 9 / 10
}

// lastFetchState remembers each tracker's previous API-fetch outcome so the
// refresh loop logs TRANSITIONS (ok→fail at warn, fail→ok at info) instead of
// re-warning on every cycle — a tracker that stays down would otherwise flood
// the log once per refresh. Keyed by tracker ID; value = last error kind
// ("" = ok). Repeat failures of the same kind log at debug. For the log only:
// what a tracker's status is comes from the stored checks (lastAPIOutcome).
var lastFetchState sync.Map

func logFetchTransition(d *Deps, t models.Tracker, errKind string) {
	prev, seen := lastFetchState.Load(t.ID)
	lastFetchState.Store(t.ID, errKind)
	switch {
	case errKind == "" && seen && prev != "":
		d.logInfof("fetch: %s (%s) recovered — API reachable again", trackerLabel(d, t), t.ID)
	case errKind != "" && (!seen || prev == ""):
		d.logWarnf("fetch: %s (%s) failed — %s", trackerLabel(d, t), t.ID, errKind)
	case errKind != "" && prev != errKind:
		d.logWarnf("fetch: %s (%s) still failing — now %s (was %s)", trackerLabel(d, t), t.ID, errKind, prev)
	case errKind != "":
		d.logDebugf("fetch: %s (%s) still failing — %s", trackerLabel(d, t), t.ID, errKind)
	}
}

// connectionKind is the tracker_events kind for one contact CHANNEL.
//
// The two channels get their own kinds, and therefore their own de-dup state,
// because they fail INDEPENDENTLY. A tracker whose API returns 500s while its
// profile scrape still works alternates api-fail, scrape-ok, api-fail, … on
// every single refresh; against one shared state machine that reads as a
// down/up pair per cycle — hundreds of rows a day that say nothing except that
// the tracker is half-working. Split, the same week records exactly one event:
// "API unreachable — Server error (500)", and nothing more until it recovers.
//
// Events written before the split carry the bare kind "connection" with no
// channel. Nothing migrates them; the readers accept all three.
func connectionKind(source string) string { return "connection_" + source }

// recordConnection persists one contact attempt's outcome: the day's rollup
// (uptime strip / Health card) plus, on a state CHANGE of that channel, a
// timeline event.
//
// De-duping goes through the stored event rather than lastFetchState, which
// lives only in memory: after a restart that map is empty, so a tracker that
// was already down would otherwise record a second "went down" event on the
// first cycle. Comparing against the last persisted event makes restarts and
// repeat failures both no-ops, the same trick recordGroupChange uses.
func recordConnection(d *Deps, t models.Tracker, source, errKind string) {
	// Pre-flight failures never touched the network, so they are a
	// CONFIGURATION state, not a connection one. Recording them would pin
	// every scrape-only tracker (no API key by design) permanently
	// "unreachable" and hold the Health card red forever. Same exemption
	// recordScrapeAttempt applies on its side.
	if isPreflightKind(errKind) {
		return
	}
	now := time.Now().UTC()
	_ = d.DB.RecordConnection(t.ID, now, errKind == "", errKind, source)

	detail := "up"
	if errKind != "" {
		detail = "down:" + errKind
	}
	kind := connectionKind(source)
	last, err := d.DB.LatestEventDetail(t.ID, kind)
	if err != nil || last == detail {
		return
	}
	// Never open a channel's timeline with a recovery: with no prior event
	// there was no outage to recover FROM, just a channel that has always
	// worked. This is what keeps the healthy half of a half-broken tracker
	// silent — the scrape succeeding is not news.
	if last == "" && detail == "up" {
		return
	}
	if err := d.DB.AddEvent(t.ID, now, kind, detail); err == nil {
		d.logDebugf("event: %s (%s) %s %s", trackerLabel(d, t), t.ID, kind, detail)
	}
}

// lastSeenDown reports whether the tracker's API failed when it was last
// contacted, from the event recordConnection keeps.
func lastSeenDown(d *Deps, trackerID string) bool {
	last, err := d.DB.LatestEventDetail(trackerID, connectionKind("api"))
	return err == nil && strings.HasPrefix(last, "down:")
}

// lastOptOutState remembers whether each tracker was opted-out on the previous
// refresh so the loop logs the TRANSITION once (a warn when it starts being
// skipped, an info if it later comes off the list) instead of every cycle.
var lastOptOutState sync.Map // trackerID → bool

func logOptOutTransition(d *Deps, t models.Tracker, opted bool) {
	prev, seen := lastOptOutState.Load(t.ID)
	lastOptOutState.Store(t.ID, opted)
	switch {
	case opted && (!seen || prev == false):
		d.logWarnf("fetch: %s (%s) skipped — tracker is on the opt-out list (defs/optout.json); not contacting it", trackerLabel(d, t), t.ID)
	case !opted && seen && prev == true:
		d.logInfof("fetch: %s (%s) no longer opted out — resuming", trackerLabel(d, t), t.ID)
	}
}

// scrapeLocks serialises all scrape activity per tracker. Every path that
// can trigger an HTTP request to a tracker's profile page (manual scrape
// endpoint, auto-sync, API-failure fallback — possibly from multiple browser
// tabs at once) must hold the tracker's lock across the ENTIRE
// evaluate→scrape→record sequence. Without it, two concurrent requests could
// both pass the policy check before either records, double-hitting the
// tracker. Rate limits protect users' accounts — they must be airtight.
var scrapeLocks sync.Map // trackerID → *sync.Mutex

func lockScrape(trackerID string) *sync.Mutex {
	m, _ := scrapeLocks.LoadOrStore(trackerID, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu
}

// tryScrapeFallback scrapes the profile page when the API is down, writing
// to the scrape layer. It goes through the full scrape policy, so a dead API
// never makes Yata scrape a tracker more often.
func tryScrapeFallback(d *Deps, t models.Tracker) {
	if strings.TrimSpace(t.Username) == "" {
		return
	}
	mu := lockScrape(t.ID)
	defer mu.Unlock()
	if removed(d, t.ID) {
		return
	}

	// Policy MUST be evaluated inside the lock — a concurrent scrape may have
	// just recorded an attempt that puts us in cooldown.
	rs := d.Reg.ResolveScrape(t.URL, t.Type)
	pol := scrape.Evaluate(d.Cfg.Settings(), t, rs, d.DB, time.Now())
	if !pol.Allowed {
		if pol.Reason == "ledger_error" {
			// Every background scrape stops while this lasts, so say why.
			d.logErrorf("scrape: %s (%s) — skipped: the scrape log can't be read or written, so the limits can't be checked", trackerLabel(d, t), t.ID)
		}
		return
	}
	result, serr := scrape.Profile(t, scrapeSpec(d, t, rs))
	recordScrapeAttempt(d, t, serr, len(result))
	if serr != nil || len(result) == 0 {
		return
	}
	if err := d.Stats.SaveScrape(t.ID, toAnyMap(result)); err != nil && !gone(err) {
		d.logErrorf("scrape: %s (%s) — could not save the scraped stats: %v", trackerLabel(d, t), t.ID, err)
		recordRefreshCheck(d, t.ID, "scrape", "store_error", len(result))
	}
}

// isPreflightKind reports whether an error kind means "we never sent a
// request" — missing credentials or no definition to fetch with. These say
// nothing about whether the tracker is up.
func isPreflightKind(kind string) bool {
	switch kind {
	case "no_key", "no_username", "no_cookie", "no_def":
		return true
	}
	return false
}

// recordScrapeAttempt logs a scrape in the rate-limit ledger whenever an HTTP
// request actually reached the tracker — including failed ones. A profile
// page that errors must not get re-hit on every refresh cycle; only
// pre-flight failures (no username/key — nothing was sent) are exempt.
// The outcome (ok / error kind) feeds the scrape-health surface: failure
// streaks and the expired-session-cookie warning, plus the connection-health
// record shared with the API fetch path.
func recordScrapeAttempt(d *Deps, t models.Tracker, serr *scrape.Error, fieldsScraped int) {
	if serr != nil && (serr.Kind == "no_username" || serr.Kind == "no_cookie" || serr.Kind == "no_key") {
		return // pre-flight failure — no request reached the tracker
	}
	kind := ""
	if serr != nil {
		kind = serr.Kind
	}
	if err := d.DB.RecordScrape(t.ID, time.Now().UTC(), serr == nil, kind); err != nil && !gone(err) {
		d.logErrorf("scrape: %s (%s) — could not record the attempt in the scrape log, so scraping is paused until it can be: %v", trackerLabel(d, t), t.ID, err)
	}
	recordConnection(d, t, "scrape", kind)
	recordRefreshCheck(d, t.ID, "scrape", kind, fieldsScraped)
}

func toAnyMap(in map[string]string) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// RunRefreshCycle refreshes every enabled tracker once. The server-side
// scheduler calls it each refresh interval; it is the only scheduled fetch, so
// stats stay fresh and alert rules are evaluated with no page open.
// Sequential by design (gentle on tracker APIs).
func RunRefreshCycle(d *Deps) {
	// One qui pull feeds every tracker's seedsize fallback for this cycle
	// (cheap no-op when the mode is off; see quiseed.go).
	refreshQUI(d)
	watchClients(d)
	refreshProwlarr(d)
	cyc := &refreshCycle{}
	for _, t := range d.Cfg.Trackers() {
		if !t.Enabled {
			continue
		}
		_ = safeRefreshTracker(d, t, false, cyc) // background loop → guarded
	}
}

// safeRefreshTracker is refreshTracker behind a per-tracker recover boundary.
// The background loop and bulkRefresh goroutines run outside chi's Recoverer, so
// one tracker's panic would otherwise kill the process. It is logged with a
// stack and reported as failed, keeping the last stored stats.
func safeRefreshTracker(d *Deps, t models.Tracker, force bool, cyc *refreshCycle) (resp models.TrackerStatsResponse) {
	// Named before the recover is installed, so the panic line never needs the
	// registry while unwinding.
	label := trackerLabel(d, t)
	defer func() {
		p := recover()
		if p == nil {
			return
		}
		d.logErrorf("refresh: %s (%s) panicked — %v\n%s", label, t.ID, p, debug.Stack())
		resp = models.TrackerStatsResponse{
			TrackerID: t.ID,
			FetchedAt: time.Now().Unix(),
			ErrorKind: "internal_error",
			Error:     "internal_error",
		}
		fillLastStored(d, &resp)
	}()
	return refreshTrackerInCycle(d, t, force, cyc)
}

// fillLastStored adds the tracker's last stored stats to a panic-path response.
// It recovers on its own: it runs inside safeRefreshTracker's deferred handler,
// so a second panic (say, from the store) would escape the boundary.
func fillLastStored(d *Deps, resp *models.TrackerStatsResponse) {
	defer func() { _ = recover() }()
	if merged, err := d.Stats.Merged(resp.TrackerID); err == nil {
		resp.Fields = merged
	}
	resp.APIUpdatedAt = d.Stats.LayerUpdatedAt(resp.TrackerID, models.SourceAPI)
}

// bulkRefreshConcurrency bounds how many trackers are refreshed at once by the
// bulk endpoint, so a user with many trackers doesn't fan out into one
// simultaneous outbound request per tracker. Each is a different host, so this
// is about total load, not per-host politeness (that's the rate limiter's job).
const bulkRefreshConcurrency = 8

// GET /api/stats — every shown tracker's stored stats and the outcome of its
// last API contact, keyed by tracker ID. Contacts nothing: the page polls it.
func storedBulkStats(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		checks, ok := storedChecks(d, w)
		if !ok {
			return
		}
		trackers := shownTrackers(d)
		out := make(map[string]models.TrackerStatsResponse, len(trackers))
		for _, t := range trackers {
			out[t.ID] = storedTrackerStats(d, t, checks[t.ID])
		}
		jsonOK(w, out)
	}
}

// GET /api/stats/{id} — one tracker's entry from GET /api/stats.
func storedSingleStats(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		t, ok := shownTracker(d, chi.URLParam(r, "id"))
		if !ok {
			jsonError(w, "tracker not found", http.StatusNotFound)
			return
		}
		checks, ok := storedChecks(d, w)
		if !ok {
			return
		}
		jsonOK(w, storedTrackerStats(d, t, checks[t.ID]))
	}
}

// storedChecks is every tracker's last outcome per channel. When they can't be
// read it answers 500 and reports false: an answer without them would say
// every tracker was never contacted, clearing a failure the page is showing.
func storedChecks(d *Deps, w http.ResponseWriter) (map[string]map[string]store.Check, bool) {
	checks, err := d.DB.Checks()
	if err != nil {
		d.logErrorf("stats: could not read the last refresh outcomes: %v", err)
		jsonError(w, "store_error", http.StatusInternalServerError)
		return nil, false
	}
	return checks, true
}

// storedTrackerStats is a tracker's entry in GET /api/stats: what a refresh
// would answer, from what is stored. The outcome of its last API contact is
// the check that contact recorded, whether a refresh or a Test made it, so it
// survives a restart. A tracker never contacted yet reports no outcome.
func storedTrackerStats(d *Deps, t models.Tracker, checks map[string]store.Check) models.TrackerStatsResponse {
	if !t.Enabled {
		return disabledStats(d, t)
	}
	resp := models.TrackerStatsResponse{TrackerID: t.ID}
	if uncontactedStats(d, t, &resp) {
		return resp
	}
	stored := storedStats(d, t.ID, &resp, true)
	if d.Reg.APIKind(t.URL, t.Type) == "none" {
		resp.OK = stored
		resp.ManualEntry = t.Type == models.TypeManual
		return resp
	}
	if at, kind, tried := lastAPIOutcome(checks); tried {
		resp.FetchedAt = at
		resp.ErrorKind, resp.Error = kind, kind
	}
	resp.OK = stored && resp.ErrorKind == ""
	return resp
}

// lastAPIOutcome is how a tracker's last API contact went, by a refresh or a
// Test: when, and what failed ("" = nothing). tried is false when there has
// been none. Everything that reports the API's status asks this, so it can't be
// up in one place and down in another.
func lastAPIOutcome(checks map[string]store.Check) (at int64, errKind string, tried bool) {
	c, tried := checks["api"]
	if tried && c.Status != "ok" && c.Detail == "" {
		return c.At, "error", true
	}
	return c.At, c.Detail, tried
}

// POST /api/stats/refresh — fetch every enabled tracker now, a bounded number
// at a time, and answer like GET /api/stats. The Refresh button and an import
// call it.
func bulkRefresh(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		trackers := shownTrackers(d)
		cyc := &refreshCycle{}
		results := make(map[string]models.TrackerStatsResponse, len(trackers))
		var mu sync.Mutex
		var wg sync.WaitGroup
		sem := make(chan struct{}, bulkRefreshConcurrency)
		for _, t := range trackers {
			if !t.Enabled {
				mu.Lock()
				results[t.ID] = disabledStats(d, t)
				mu.Unlock()
				continue
			}
			wg.Add(1)
			go func(t models.Tracker) {
				defer wg.Done()
				sem <- struct{}{}        // acquire a slot (blocks past the cap)
				defer func() { <-sem }() // release
				res := safeRefreshTracker(d, t, true, cyc)
				mu.Lock()
				results[t.ID] = res
				mu.Unlock()
			}(t)
		}
		wg.Wait()
		jsonOK(w, results)
	}
}

// disabledStats is a disabled tracker's entry: nothing is contacted, but its
// stored stats come back, so the dashboard's Disabled filter can show what
// Yata last had.
func disabledStats(d *Deps, t models.Tracker) models.TrackerStatsResponse {
	resp := models.TrackerStatsResponse{TrackerID: t.ID, ErrorKind: "disabled", Error: "disabled"}
	if merged, err := d.Stats.Merged(t.ID); err == nil {
		resp.Fields = merged
	}
	resp.APIUpdatedAt = d.Stats.LayerUpdatedAt(t.ID, models.SourceAPI)
	// Typed-in numbers still say so, as they do while the tracker is enabled.
	resp.ManualEntry = t.Type == models.TypeManual && d.Reg.APIKind(t.URL, t.Type) == "none"
	return resp
}

// POST /api/stats/{id}/refresh — fetch one tracker now: a Retry, a
// per-tracker refresh, or a saved tracker.
func singleRefresh(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		t, ok := shownTracker(d, chi.URLParam(r, "id"))
		if !ok {
			jsonError(w, "tracker not found", http.StatusNotFound)
			return
		}
		if !t.Enabled {
			jsonOK(w, disabledStats(d, t))
			return
		}
		// chi's Recoverer would give a bare 500; this keeps the stored stats.
		jsonOK(w, safeRefreshTracker(d, t, true, nil))
	}
}
