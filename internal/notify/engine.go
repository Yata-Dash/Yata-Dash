package notify

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/parse"
)

// Logger is the subset of the app logger the engine uses (avoids an import cycle).
type Logger interface {
	Infof(string, ...any)
	Warnf(string, ...any)
	Debugf(string, ...any)
}

// ConfigSource provides the current notification config to the engine.
type ConfigSource interface {
	Notifications() models.NotificationConfig
}

// Recorder receives every alert the engine raises, whether or not any
// destination is configured. It is what makes the app itself a destination —
// see ALERTS_PANEL_PLAN.md. Nil is allowed: the engine then behaves as it did
// before, webhooks only.
type Recorder interface {
	RecordAlert(ruleID, ruleName, trackerID, trackerName, title, body string)
}

// numericFields are stat fields exposed to conditions as numbers, with the unit
// used for comparison. Sizes compare in GiB, durations in days.
var numericFields = map[string]string{
	"ratio":               "",
	"buffer":              "GiB",
	"uploaded":            "GiB",
	"downloaded":          "GiB",
	"seed_size":           "GiB",
	"seeding":             "",
	"leeching":            "",
	"warnings":            "",
	"hit_and_runs":        "",
	"active_hit_and_runs": "",
	"bonus_points":        "",
	"avg_seed_time":       "days",
	"total_seedtime":      "days",
}

// quiFieldLabels names the per-tracker qui problem counts (see
// internal/api/quiproblems.go). They are ordinary numeric fields to the
// evaluator — absent when qui alerts are off or qui could not be read, so a
// rule on them stays quiet rather than reading 0 — and only need naming here.
var quiFieldLabels = map[string]string{
	"qui_unregistered":  "unregistered torrents",
	"qui_tracker_down":  "torrents with tracker down",
	"qui_tracker_error": "torrents with tracker error",
	"qui_errored":       "errored torrents",
	"qui_seed_stopped":  "torrents stopped before their minimum seed time",
}

// rulePhase is where one rule stands for one tracker.
//
//	clear   → fired    the conditions became true, and it was sent
//	clear   → waiting  they became true within the cooldown of the last one
//	waiting → fired    still true when the cooldown ended, so sent then
//	any     → clear    they stopped being true
//
// A rule that is off, removed or doesn't cover the tracker has no phase, which
// reads as clear: turned on again, it starts afresh.
type rulePhase int

const (
	ruleClear rulePhase = iota
	ruleWaiting
	ruleFired
)

// Engine evaluates alert rules against fresh stats and fires webhooks on the
// rising edge (false→true) of a rule. State is kept in memory; the first
// evaluation per tracker after start "primes" silently so a restart never
// re-fires conditions that are already true.
type Engine struct {
	cfg ConfigSource
	log Logger
	rec Recorder

	mu        sync.Mutex
	phases    map[string]map[string]rulePhase // trackerID → ruleID → where it stands
	lastFired map[string]time.Time            // "ruleID|trackerID" → last notification time
	prevVals  map[string]map[string]string    // trackerID → field → previous raw value
	primed    map[string]bool                 // trackerID → baseline established
	// targetState is EvaluateTargets' edge-tracking state: trackerID → target
	// row key → met, as of the last pass. Separate from prevVals/primed
	// because target rows are per-tracker structural data (rows can appear/
	// disappear as the user edits targets), not a single field snapshot.
	targetState map[string]map[string]bool
	// pinState is EvaluatePins' edge-tracking state: pinned-chain key →
	// whether its next hop was fully met last time. Flat, not per tracker,
	// because the tracker a pin is measured from moves as the user advances.
	pinState map[string]bool
}

// SetRecorder attaches the in-app alert store. Separate from New so the
// engine can be built before the store, and so tests that only care about
// webhook behaviour need not supply one.
func (e *Engine) SetRecorder(r Recorder) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.rec = r
}

// New creates an alert engine.
func New(cfg ConfigSource, log Logger) *Engine {
	return &Engine{
		cfg:         cfg,
		log:         log,
		phases:      map[string]map[string]rulePhase{},
		lastFired:   map[string]time.Time{},
		prevVals:    map[string]map[string]string{},
		primed:      map[string]bool{},
		targetState: map[string]map[string]bool{},
		pinState:    map[string]bool{},
	}
}

// TrendContext carries the standing-guard signals for one evaluation pass.
// Nil pointers = no signal → the condition is false. The zero value is what
// callers without trend data (some tests) pass.
type TrendContext struct {
	RatioMinEtaDays   *float64
	BufferZeroEtaDays *float64
	SeedSizeDropPct   *float64
	SeedingDropPct    *float64
	// GoalsBehind carries goal_behind_pace's signal: one descriptive entry
	// per dated target row (see internal/api/pacing.go) currently behind or
	// overdue on its deadline. Empty/nil = on pace for every dated goal.
	GoalsBehind []string

	// ScrapeLimited and CookieExpired were header banners dismissed to
	// sessionStorage, so they came back every session and were re-dismissed
	// forever. As conditions they get a rule's cooldown, a per-tracker name,
	// and a place in the notification centre — and they can be webhooked, which
	// a banner never could.
	ScrapeLimited bool
	// CookieExpiredKind is the failure kind behind CookieExpired, for the
	// message ("http_403" reads very differently from "login_page").
	CookieExpiredKind string

	// ProwlarrFailingHours is for how long Prowlarr has had errors from the
	// tracker, while it is leaving it alone, and ProwlarrRetry when it may try
	// it again.
	ProwlarrFailingHours *float64
	ProwlarrRetry        time.Time
}

// FieldProwlarrFailing is the condition on ProwlarrFailingHours. Prowlarr is
// asked only for a rule that has it.
const FieldProwlarrFailing = "prowlarr_failing_hours"

// CookieExpired reports whether the session cookie has stopped working.
func (t TrendContext) CookieExpired() bool { return t.CookieExpiredKind != "" }

// Evaluate runs every rule for one tracker against its merged stats. reachable
// reports whether the latest fetch succeeded (drives the `reachable` field).
// trends carries this pass's standing-guard signals (zero value if the caller
// has none to offer).
func (e *Engine) Evaluate(t models.Tracker, merged models.MergedStats, reachable bool, trends TrendContext) {
	e.mu.Lock()
	defer e.mu.Unlock()

	// Read under the lock: with rules from before an Announce, this pass would
	// forget the phases it has just recorded, and the next would fire again.
	cfg := e.cfg.Notifications()
	if len(cfg.Rules) == 0 {
		delete(e.phases, t.ID)
		return
	}

	prev := e.prevVals[t.ID]
	if prev == nil {
		prev = map[string]string{}
	}
	cur := rawValues(merged)
	primed := e.primed[t.ID]
	phases := map[string]rulePhase{} // only the rules evaluated below keep one

	for _, rule := range cfg.Rules {
		if !covers(rule, t.ID) {
			continue
		}
		matched := evalRule(rule, merged, cur, prev, reachable, trends)
		phase := e.phases[t.ID][rule.ID]
		switch {
		case !matched:
			phase = ruleClear
		case phase == ruleFired:
		case primed || phase == ruleWaiting:
			phase = e.fire(cfg, rule, t, merged, cur, prev, reachable, trends)
		default:
			// Already true when Yata started. Webhooks stay silent — priming
			// exists so a restart does not re-blast them, and a webhook says
			// "this just changed", which this did not.
			//
			// The panel is the other thing: a standing worklist. A login
			// deadline that is already close is exactly what belongs on it, and
			// without this it would never appear at all — the condition only
			// fires on a false→true edge, so it would wait until the user fixed
			// it and let it lapse again.
			if standingRule(rule) {
				e.recordOnly(cfg, rule, t, describeMatch(rule, merged, cur, prev, reachable, trends))
			}
			phase = ruleFired
		}
		phases[rule.ID] = phase
	}
	e.phases[t.ID] = phases

	// Update previous-value snapshot + mark primed for next time.
	e.prevVals[t.ID] = cur
	e.primed[t.ID] = true
}

// covers reports whether a rule is on and applies to the tracker.
func covers(rule models.AlertRule, trackerID string) bool {
	return rule.Enabled && len(rule.Conditions) > 0 && rule.Matches(trackerID)
}

// ForgetInactive drops the phase of every rule that no longer covers a tracker.
// Call it after saving the rules: Evaluate does the same, but a rule turned off
// and on again before its next pass would keep the old phase.
func (e *Engine) ForgetInactive() {
	e.mu.Lock()
	defer e.mu.Unlock()
	active := map[string]models.AlertRule{}
	for _, rule := range e.cfg.Notifications().Rules {
		active[rule.ID] = rule
	}
	for trackerID, phases := range e.phases {
		for ruleID := range phases {
			if !covers(active[ruleID], trackerID) {
				delete(phases, ruleID)
			}
		}
	}
}

// Announce immediately fires the given (typically newly-created) rules for any
// in-scope tracker that ALREADY meets their conditions, using last-known merged
// stats. This gives the user instant confirmation on setup instead of waiting
// for a future transition. It records firing state so the normal edge-triggered
// evaluation won't re-fire the same already-true condition.
//
// hold keeps a tracker from being removed while its rules are decided, until
// release; ok is false for one removed since trackers was read, which is
// skipped. It is called without the engine's lock, which a refresh takes while
// it holds off removals itself: the other order could deadlock.
func (e *Engine) Announce(rules []models.AlertRule, trackers []models.Tracker, mergedFn func(string) models.MergedStats, trendFn func(string) TrendContext, hold func(trackerID string) (release func(), ok bool)) {
	cfg := e.cfg.Notifications()

	// Gather each in-scope tracker's stats and trends once, BEFORE taking the
	// lock: trendFn is slow and would stall Evaluate. Neither reads engine state.
	type snapshot struct {
		merged models.MergedStats
		cur    map[string]string
		trends TrendContext
	}
	snaps := map[string]snapshot{}
	for _, t := range trackers {
		if !t.Enabled {
			continue
		}
		if _, done := snaps[t.ID]; done {
			continue
		}
		for _, rule := range rules {
			if !covers(rule, t.ID) {
				continue
			}
			merged := mergedFn(t.ID)
			snaps[t.ID] = snapshot{merged: merged, cur: rawValues(merged), trends: trendFn(t.ID)}
			break
		}
	}

	decide := func(t models.Tracker, s snapshot) {
		release, ok := hold(t.ID)
		if !ok {
			return
		}
		defer release()
		e.mu.Lock()
		defer e.mu.Unlock()
		prev := e.prevVals[t.ID]
		if prev == nil {
			prev = map[string]string{}
		}
		for _, rule := range rules {
			if !covers(rule, t.ID) {
				continue
			}
			matched := evalRule(rule, s.merged, s.cur, prev, true, s.trends)
			phase := e.phases[t.ID][rule.ID]
			switch {
			case !matched:
				phase = ruleClear
			case phase != ruleFired:
				phase = e.fire(cfg, rule, t, s.merged, s.cur, prev, true, s.trends)
			}
			// Record state but DON'T mark the tracker primed — let normal
			// priming baseline the OTHER (existing) rules silently.
			if e.phases[t.ID] == nil {
				e.phases[t.ID] = map[string]rulePhase{}
			}
			e.phases[t.ID][rule.ID] = phase
		}
	}
	for _, t := range trackers {
		if s, ok := snaps[t.ID]; ok {
			decide(t, s)
		}
	}
}

// EventContext describes a one-shot tracker event being evaluated: a
// promotion/demotion (internal/api/stats.go's recordGroupChange) or a target
// row crossing into met (EvaluateTargets below). Unlike Evaluate's level-
// triggered conditions, these happen once, at the moment they're detected —
// there is no "currently true" state to poll later.
type EventContext struct {
	Kind   string // "promoted" | "demoted" | "target_met" | "pathway_ready"
	Detail string // human text, e.g. "promoted: User → Power User" or "met target 3/5 — Ratio"
}

// EvaluateEvent fires every rule matching a one-shot tracker event. A
// condition matches in event context when its field equals ev.Kind (any op
// counts as is_true for event fields); other conditions in the same rule
// still evaluate against merged/cur/prev as usual, so e.g. "promoted AND
// ratio < 1" only fires alongside a real promotion. Cooldown/destination
// logic is identical to fire() (via send) — but phases/primed are never
// touched, since events aren't a level that can stay "on".
func (e *Engine) EvaluateEvent(t models.Tracker, merged models.MergedStats, ev EventContext, trends TrendContext) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.evaluateEventLocked(t, merged, ev, trends)
}

// evaluateEventLocked is EvaluateEvent's body, factored out so EvaluateTargets
// (which already holds e.mu while diffing per-row state) can fire several
// target_met events in one pass without re-entering the mutex.
func (e *Engine) evaluateEventLocked(t models.Tracker, merged models.MergedStats, ev EventContext, trends TrendContext) {
	cfg := e.cfg.Notifications()
	if len(cfg.Rules) == 0 {
		return
	}
	prev := e.prevVals[t.ID]
	if prev == nil {
		prev = map[string]string{}
	}
	cur := rawValues(merged)
	for _, rule := range cfg.Rules {
		if !rule.Enabled || len(rule.Conditions) == 0 {
			continue
		}
		if !rule.Matches(t.ID) {
			continue
		}
		if !evalEventRule(rule, ev, merged, cur, prev, trends) {
			continue
		}
		e.send(cfg, rule, t, describeEvent(rule, ev, merged, cur, prev, trends))
	}
}

// evalEventRule is evalRule's event-context counterpart: a condition matching
// ev.Kind counts as true regardless of its op; everything else falls back to
// the normal evalCondition (reachable=true — an event is only ever raised
// from a live, successful refresh).
func evalEventRule(rule models.AlertRule, ev EventContext, merged models.MergedStats, cur, prev map[string]string, trends TrendContext) bool {
	any := rule.Match == "any"
	for _, c := range rule.Conditions {
		ok := c.Field == ev.Kind || evalCondition(c, merged, cur, prev, true, trends)
		if any && ok {
			return true
		}
		if !any && !ok {
			return false
		}
	}
	return !any
}

// describeEvent renders a rule's fired message for an event: the triggering
// condition uses ev.Detail (the real promotion/demotion/target text) instead
// of describeCondition's generic "fires when…" wording, which only shows up
// in normal Evaluate/DryRun previews where the event never actually matches.
func describeEvent(rule models.AlertRule, ev EventContext, merged models.MergedStats, cur, prev map[string]string, trends TrendContext) string {
	parts := make([]string, 0, len(rule.Conditions))
	for _, c := range rule.Conditions {
		if c.Field == ev.Kind {
			parts = append(parts, ev.Detail)
			continue
		}
		// Other EVENT fields in the same rule (e.g. the seeded "promoted OR
		// demoted" rule) describe as "fires when…" placeholders — meta-text,
		// not information about THIS firing — so they're dropped from the
		// message. Non-event conditions still describe their live values.
		if isEventField(c.Field) {
			continue
		}
		parts = append(parts, describeCondition(c, merged, cur, prev, trends))
	}
	return strings.Join(parts, conditionSep(rule))
}

// isEventField reports whether a condition field is a one-shot event kind.
func isEventField(f string) bool {
	return f == "promoted" || f == "demoted" || f == "target_met" || f == "pathway_ready"
}

// PinRow is one pinned path as the edge tracker sees it: the chain's identity,
// which tracker its next hop is measured from, and whether every listed
// requirement on that hop is met. Label is the event's human text.
type PinRow struct {
	Key       string
	Label     string
	TrackerID string
	Ready     bool
	// Unknown: still pinned, but its next hop can't be measured now. Ready
	// says nothing then, and what was last known of it is kept.
	Unknown bool
}

// EvaluatePins fires a pathway_ready event for each pin whose next hop goes
// from not-all-met to all-met. Same rules as EvaluateTargets: first sighting
// primes silently, and only pins measured from the tracker that was just
// refreshed are diffed — the others are carried across untouched, since
// their numbers are not the ones that just moved, and so are those that can't
// be measured now. Pins absent from the pass (unpinned) drop out of the state.
func (e *Engine) EvaluatePins(t models.Tracker, merged models.MergedStats, rows []PinRow, trends TrendContext) {
	e.mu.Lock()
	defer e.mu.Unlock()

	next := make(map[string]bool, len(rows))
	for _, row := range rows {
		was, known := e.pinState[row.Key]
		if row.Unknown || row.TrackerID != t.ID {
			if known {
				next[row.Key] = was
			}
			continue
		}
		next[row.Key] = row.Ready
		if !known {
			continue
		}
		if !was && row.Ready {
			ev := EventContext{Kind: "pathway_ready", Detail: "path requirements met — " + row.Label}
			e.evaluateEventLocked(t, merged, ev, trends)
		}
	}
	e.pinState = next
}

// TargetRow is one evaluated target row for event tracking — an EDGE unit,
// not a display unit: any_of alternatives are separate rows here even though
// they collapse to one logical row in the target_met message's m/T (see
// internal/api/targeteval.go).
type TargetRow struct {
	Key   string // stable identity, e.g. "uploaded", "min_counts.vanguard_seeds", "any_of.0"
	Label string // display label, e.g. "Ratio", "One of: Uploaded"
	Met   bool
}

// EvaluateTargets diffs rows against the tracker's previous snapshot and
// fires a target_met event for each row transitioning unmet→met. First
// sighting of a tracker OR of a new row key primes silently (no fire) — a
// restart or a newly-added target must never fire on data that was already
// true. Rows absent from this pass (the user removed a target) simply drop
// out of the tracked state. logicalMet/logicalTotal are precomputed by the
// caller and feed the m/T in the fired message.
func (e *Engine) EvaluateTargets(t models.Tracker, merged models.MergedStats, rows []TargetRow, logicalMet, logicalTotal int, trends TrendContext) {
	e.mu.Lock()
	defer e.mu.Unlock()

	state := e.targetState[t.ID]
	next := make(map[string]bool, len(rows))
	for _, row := range rows {
		wasMet, known := state[row.Key]
		next[row.Key] = row.Met
		if !known {
			continue // new tracker or new row key — prime silently
		}
		if !wasMet && row.Met {
			ev := EventContext{Kind: "target_met", Detail: fmt.Sprintf("met target %d/%d — %s", logicalMet, logicalTotal, row.Label)}
			e.evaluateEventLocked(t, merged, ev, trends)
		}
	}
	e.targetState[t.ID] = next
}

// fire sends a matching rule's message to its destinations and returns the
// phase it is in now: waiting if the cooldown held the message back.
func (e *Engine) fire(cfg models.NotificationConfig, rule models.AlertRule, t models.Tracker,
	merged models.MergedStats, cur, prev map[string]string, reachable bool, trends TrendContext) rulePhase {
	if !e.send(cfg, rule, t, describeMatch(rule, merged, cur, prev, reachable, trends)) {
		return ruleWaiting
	}
	return ruleFired
}

// thresholdOps are the comparisons that describe a MEASUREMENT against a line.
var thresholdOps = map[string]bool{"lt": true, "lte": true, "gt": true, "gte": true}

// standingRule reports whether a rule describes a condition that stays true for
// as long as the problem lasts — the only kind worth listing in the panel
// merely for being true when Yata started.
//
// The test is the operator, not the field. A threshold ("login_days_remaining
// ≤ 7") is a measurement: still true at startup means the problem is
// outstanding right now, and the user should see it. A state or event predicate
// ("reachable is true", "promoted") describes a TRANSITION, and its value at
// startup says nothing about whether one was missed — "reachable is true"
// matches every healthy tracker, so recording those would open the panel with a
// row per tracker saying nothing is wrong.
//
// Erring towards silence: a standing state predicate ("reachable is false")
// is missed until it next changes. Better than a panel nobody reads.
// standingProblems are the boolean fields that describe an ongoing fault
// rather than a state of health. The operator test alone excluded them, which
// is why the seeded scrape-limit and expired-cookie rules never appeared on a
// restart: they are is_true predicates, and both are exactly the kind of
// outstanding problem the panel exists to list.
//
// The FIELD alone does not make a rule a standing problem, because these are
// booleans and either polarity is expressible. "scrape_limited is_false" is
// true of every tracker that is fine, so priming on it would fill the panel
// with good news for the whole list — the same fault "reachable is_true"
// causes, which is why the operator test exists at all.
var standingProblems = map[string]bool{"scrape_limited": true, "cookie_expired": true}

func standingRule(rule models.AlertRule) bool {
	for _, c := range rule.Conditions {
		if thresholdOps[c.Op] {
			continue
		}
		if c.Op == "is_true" && standingProblems[c.Field] {
			continue
		}
		return false
	}
	return len(rule.Conditions) > 0
}

// recordOnly puts a matched condition into the in-app panel without notifying
// anywhere. Used for conditions already true at startup, which are worth
// listing but are not news.
//
// Deliberately not a flag on send(): send is the one place every alert
// converges, and a "don't actually send" branch there is one edit away from
// silently swallowing real webhooks.
func (e *Engine) recordOnly(cfg models.NotificationConfig, rule models.AlertRule, t models.Tracker, detail string) {
	if e.rec == nil {
		return
	}
	// Routing applies here too. Without this a rule addressed to a webhook only
	// would still appear in the centre, purely because it happened to be true
	// at startup — the one path where "record" and "deliver" could disagree.
	if inApp, _ := SplitDestinations(resolveDestinations(cfg, rule)); !inApp {
		return
	}
	e.rec.RecordAlert(rule.ID, rule.Name, t.ID, t.Name,
		fmt.Sprintf("Yata alert: %s", rule.Name),
		fmt.Sprintf("%s — %s", t.Name, detail))
}

// send delivers a rule's message to its destinations, respecting cooldown.
// Shared by fire() (level-triggered rules from Evaluate/Announce) and the
// one-shot event path (EvaluateEvent/EvaluateTargets) — everything past
// "what's the detail text" is identical. It reports whether the message went
// out; an event the cooldown holds back is dropped, as it is over by then.
func (e *Engine) send(cfg models.NotificationConfig, rule models.AlertRule, t models.Tracker, detail string) bool {
	key := rule.ID + "|" + t.ID
	if cd := time.Duration(rule.CooldownMins) * time.Minute; cd > 0 {
		if last, ok := e.lastFired[key]; ok && time.Since(last) < cd {
			return false
		}
	}
	title := fmt.Sprintf("Yata alert: %s", rule.Name)
	msg := fmt.Sprintf("%s — %s", t.Name, detail)

	// Stamped before anything is delivered. Cooldown was only ever tracked for
	// users who had somewhere to send to, so a destination-less user had none at
	// all — invisible while the alert was being dropped, one row per poll now.
	e.lastFired[key] = time.Now()

	// The notification centre is a destination like any other, which is what
	// lets one rule go in-app only and the next to Discord only. A rule that
	// picks nothing gets both, so an install with no webhook still works — the
	// whole point of the panel.
	inApp, webhooks := SplitDestinations(resolveDestinations(cfg, rule))
	if inApp && e.rec != nil {
		e.rec.RecordAlert(rule.ID, rule.Name, t.ID, t.Name, title, msg)
	}
	for _, d := range webhooks {
		go func(dest models.NotifyDestination) {
			if err := Send(dest, title, msg); err != nil {
				if e.log != nil {
					e.log.Warnf("notify: %q → %s failed: %v", rule.Name, dest.Name, err)
				}
				return
			}
			if e.log != nil {
				e.log.Infof("notify: %q fired → %s (%s)", rule.Name, dest.Name, t.Name)
			}
		}(d)
	}
	return true
}

// resolveDestinations returns the enabled destinations a rule targets (empty
// rule.Destinations = all enabled destinations).
func resolveDestinations(cfg models.NotificationConfig, rule models.AlertRule) []models.NotifyDestination {
	return ResolveDestinations(cfg, rule.Destinations)
}

// SplitDestinations separates the notification centre from the webhooks.
//
// A partition rather than a filter so a caller cannot accidentally hand the
// centre to Send(), which has no URL to POST to. Send() refuses it as well —
// two guards, because the failure would otherwise be silent.
func SplitDestinations(dests []models.NotifyDestination) (inApp bool, webhooks []models.NotifyDestination) {
	for _, d := range dests {
		if d.IsInApp() {
			inApp = true
			continue
		}
		webhooks = append(webhooks, d)
	}
	return inApp, webhooks
}

// ResolveDestinations returns the enabled destinations matching ids (empty =
// all enabled destinations). Exported so callers outside this package can
// resolve a destination-ID list the same way rules do — the weekly digest
// (internal/api/digest.go) resolves NotificationConfig.Digest.Destinations
// through this exact function.
func ResolveDestinations(cfg models.NotificationConfig, ids []string) []models.NotifyDestination {
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	var out []models.NotifyDestination
	for _, d := range cfg.Destinations {
		if !d.Enabled {
			continue
		}
		if len(want) == 0 || want[d.ID] {
			out = append(out, d)
		}
	}
	return out
}

func evalRule(rule models.AlertRule, merged models.MergedStats, cur, prev map[string]string, reachable bool, trends TrendContext) bool {
	any := rule.Match == "any"
	for _, c := range rule.Conditions {
		ok := evalCondition(c, merged, cur, prev, reachable, trends)
		if any && ok {
			return true
		}
		if !any && !ok {
			return false
		}
	}
	// AND with all true → true; OR with none true → false.
	return !any
}

func evalCondition(c models.Condition, merged models.MergedStats, cur, prev map[string]string, reachable bool, trends TrendContext) bool {
	switch c.Field {
	case "reachable":
		return boolMatch(c.Op, reachable)
	case "freeleech_active":
		_, active := merged["active_event"]
		return boolMatch(c.Op, active)
	case "unread_mail", "unread_notifications":
		// Scraped presence flags ("true"/"false"; unset = unknown → not true).
		return boolMatch(c.Op, cur[c.Field] == "true")
	case "hit_and_runs_rose":
		// Polled, but true only in the pass that sees the count go up, so it
		// fires once for each new hit and run.
		return boolMatch(c.Op, hnrRose(cur, prev))
	case "promoted", "demoted", "target_met", "pathway_ready":
		// One-shot event fields only ever match inside EvaluateEvent's
		// point-in-time firing — a level-triggered poll (Evaluate/Announce)
		// or a dry-run preview has no "event happening right now" to see.
		return false
	// Standing guards — polled predictive-decline signals (internal/stats's
	// DeclineSignals, threaded in via TrendContext). A nil signal always
	// reads false: no history/not declining is neither above nor below
	// anything, never a false positive.
	case "ratio_min_eta_days":
		return trendMatch(c, trends.RatioMinEtaDays)
	case "buffer_zero_eta_days":
		return trendMatch(c, trends.BufferZeroEtaDays)
	case "seed_size_drop_7d_pct":
		return trendMatch(c, trends.SeedSizeDropPct)
	case "seeding_drop_7d_pct":
		return trendMatch(c, trends.SeedingDropPct)
	case "goal_behind_pace":
		return boolMatch(c.Op, len(trends.GoalsBehind) > 0)
	case "scrape_limited":
		return boolMatch(c.Op, trends.ScrapeLimited)
	case "cookie_expired":
		return boolMatch(c.Op, trends.CookieExpired())
	case FieldProwlarrFailing:
		return trendMatch(c, trends.ProwlarrFailingHours)
	}
	if c.Op == "changed" {
		p, hadPrev := prev[c.Field]
		return hadPrev && p != cur[c.Field]
	}
	// Numeric comparison.
	unit := numericFields[c.Field]
	have, ok := numericValue(c.Field, unit, cur[c.Field])
	if !ok {
		return false
	}
	want, ok := thresholdValue(c.Field, unit, c.Value)
	if !ok {
		return false
	}
	return compareNum(c.Op, have, want)
}

// hnrRose reports whether the hit and run count went up since the last pass.
// No previous value is no rise: a tracker's first count is not news.
func hnrRose(cur, prev map[string]string) bool {
	was, ok := prev["hit_and_runs"]
	if !ok {
		return false
	}
	a, okA := numericValue("hit_and_runs", "", was)
	b, okB := numericValue("hit_and_runs", "", cur["hit_and_runs"])
	return okA && okB && b > a
}

// thresholdValue parses a condition's threshold. It differs from
// numericValue in one place: on a duration field a bare number is days, the
// unit the Alerts tab asks for, whereas a bare stat value is seconds, as the
// APIs report it. Read as seconds, a rule of "avg seed time >= 30" fired at
// 30 seconds. A threshold with units ("3M 6D") reads the same either way.
func thresholdValue(field, unit, raw string) (float64, bool) {
	if unit == "days" {
		if v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64); err == nil {
			return v, true
		}
	}
	return numericValue(field, unit, raw)
}

// trendMatch evaluates a standing-guard condition against its live trend
// signal. signal is already a plain float (no field/unit parsing needed) —
// only c.Value goes through numericValue.
func trendMatch(c models.Condition, signal *float64) bool {
	if signal == nil {
		return false
	}
	want, ok := numericValue(c.Field, "", c.Value)
	if !ok {
		return false
	}
	return compareNum(c.Op, *signal, want)
}

// compareNum applies a condition's op to two already-parsed numbers. Shared
// by evalCondition's merged-stat path and trendMatch's standing-guard path.
func compareNum(op string, have, want float64) bool {
	switch op {
	case "lt":
		return have < want
	case "lte":
		return have <= want
	case "gt":
		return have > want
	case "gte":
		return have >= want
	case "eq":
		return have == want
	case "ne":
		return have != want
	}
	return false
}

func boolMatch(op string, v bool) bool {
	switch op {
	case "is_true":
		return v
	case "is_false":
		return !v
	}
	return false
}

// numericValue parses a field/condition string into a comparable number in the
// field's unit (GiB for sizes, days for durations, raw otherwise).
func numericValue(field, unit, raw string) (float64, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false
	}
	switch unit {
	case "GiB":
		if g := parse.SizeToGiB(raw); g != nil {
			return *g, true
		}
		// Bare number → already GiB.
		return parse.AnyFloat(raw), true
	case "days":
		if s := parse.SeedTimeToSeconds(raw); s != nil {
			return *s / 86400.0, true
		}
		return parse.AnyFloat(raw), true
	default:
		return parse.AnyFloat(raw), true
	}
}

// rawValues flattens merged fields to plain strings, for changed-detection and
// alert text. A number is written out in full, never as "5e+06".
func rawValues(merged models.MergedStats) map[string]string {
	out := make(map[string]string, len(merged))
	for k, f := range merged {
		if n, ok := f.Value.(float64); ok {
			out[k] = strconv.FormatFloat(n, 'f', -1, 64)
			continue
		}
		out[k] = fmt.Sprintf("%v", f.Value)
	}
	return out
}

// eventDescription renders the active event banner text plus its end time
// (e.g. "Global Freeleech (ends Jan 5, 2026 3:00 PM UTC)"). Used so event
// alerts carry the real announcement, not just "freeleech active".
func eventDescription(merged models.MergedStats) string {
	text := ""
	if f, ok := merged["active_event"]; ok {
		text = strings.TrimSpace(fmt.Sprintf("%v", f.Value))
	}
	if text == "" {
		text = "event active"
	}
	out := "event: " + text
	if f, ok := merged["active_event_ends_at"]; ok {
		if sec := toUnixSeconds(f.Value); sec > 0 {
			out += " (ends " + time.Unix(sec, 0).Format("Jan 2, 2006 3:04 PM MST") + ")"
		}
	}
	return out
}

// toUnixSeconds coerces a stored value (JSON number, int, or numeric string)
// to a unix-seconds int64. Returns 0 when it can't be parsed.
func toUnixSeconds(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(n), 64); err == nil {
			return int64(f)
		}
	}
	return 0
}

// describeMatch builds a human description of why a rule fired.
func describeMatch(rule models.AlertRule, merged models.MergedStats, cur, prev map[string]string, reachable bool, trends TrendContext) string {
	parts := make([]string, 0, len(rule.Conditions))
	for _, c := range rule.Conditions {
		parts = append(parts, describeCondition(c, merged, cur, prev, trends))
	}
	return strings.Join(parts, conditionSep(rule))
}

// describeCondition renders one condition's human description. It is the
// single source of wording for BOTH live alert messages (describeMatch) and
// dry-run previews (describeDryRun) — change it here and both stay in sync.
func describeCondition(c models.Condition, merged models.MergedStats, cur, prev map[string]string, trends TrendContext) string {
	switch c.Field {
	case "reachable":
		if c.Op == "is_false" {
			return "tracker unreachable"
		}
		return "tracker reachable"
	case "freeleech_active":
		if c.Op == "is_true" {
			// Pass the actual banner text + end time through — these events
			// aren't always freeleech (open registration, double-upload, …).
			return eventDescription(merged)
		}
		return "no active event"
	case "unread_mail":
		if c.Op == "is_true" {
			return "unread mail waiting"
		}
		return "no unread mail"
	case "unread_notifications":
		if c.Op == "is_true" {
			return "unread notifications waiting"
		}
		return "no unread notifications"
	case "promoted":
		return "promoted (fires when a promotion happens)"
	case "demoted":
		return "demoted (fires when a demotion happens)"
	case "target_met":
		return "target met (fires when a target is reached)"
	case "hit_and_runs_rose":
		if !hnrRose(cur, prev) {
			return "no new hit and run"
		}
		return fmt.Sprintf("new hit and run: %s → %s", prev["hit_and_runs"], cur["hit_and_runs"])
	case "pathway_ready":
		return "pinned path ready (fires when every requirement for the next hop is met)"
	case "ratio_min_eta_days":
		if trends.RatioMinEtaDays == nil {
			return "ratio not declining toward the minimum"
		}
		return fmt.Sprintf("ratio hits tracker minimum in ~%s days (%s %s)", formatDays(*trends.RatioMinEtaDays), opSymbol(c.Op), c.Value)
	case "buffer_zero_eta_days":
		if trends.BufferZeroEtaDays == nil {
			return "buffer not shrinking"
		}
		return fmt.Sprintf("buffer runs out in ~%s days (%s %s)", formatDays(*trends.BufferZeroEtaDays), opSymbol(c.Op), c.Value)
	case "seed_size_drop_7d_pct":
		if trends.SeedSizeDropPct == nil {
			return "seed size not dropping"
		}
		return fmt.Sprintf("seed size down %s%% over 7d (%s %s%%)", formatPct(*trends.SeedSizeDropPct), opSymbol(c.Op), c.Value)
	case "seeding_drop_7d_pct":
		if trends.SeedingDropPct == nil {
			return "seeding count not dropping"
		}
		return fmt.Sprintf("seeding count down %s%% over 7d (%s %s%%)", formatPct(*trends.SeedingDropPct), opSymbol(c.Op), c.Value)
	case "scrape_limited":
		if !trends.ScrapeLimited {
			return "not at the daily scrape limit"
		}
		return "hit the daily scrape limit"
	case "cookie_expired":
		if !trends.CookieExpired() {
			return "session cookie working"
		}
		return "session cookie expired (" + trends.CookieExpiredKind + ") — re-copy it in Settings → Trackers"
	case FieldProwlarrFailing:
		if trends.ProwlarrFailingHours == nil {
			return "not known to be blocked in Prowlarr"
		}
		text := "Prowlarr has stopped using it, after errors for " + fmtHours(*trends.ProwlarrFailingHours)
		if left := time.Until(trends.ProwlarrRetry).Hours(); left > 0 {
			text += "; it tries again in " + fmtHours(left)
		}
		return text
	case "goal_behind_pace":
		if c.Op == "is_false" {
			return "on pace for all goals"
		}
		if len(trends.GoalsBehind) == 0 {
			return "not behind on any goal"
		}
		return "behind goal pace: " + strings.Join(trends.GoalsBehind, ", ")
	}
	if label, ok := quiFieldLabels[c.Field]; ok {
		// Client-side counts, so say so: "3 unregistered torrents" is a
		// qBittorrent observation, not something the tracker reported.
		have := cur[c.Field]
		if have == "" {
			return label + ": torrent client not read"
		}
		return fmt.Sprintf("%s %s %s %s (torrent client)", label, have, opSymbol(c.Op), c.Value)
	}
	if c.Op == "changed" {
		return fmt.Sprintf("%s changed: %s → %s", c.Field, prev[c.Field], cur[c.Field])
	}
	have := cur[c.Field]
	if have == "" {
		have = "—" // no data for this field (e.g. never scraped)
	}
	// Durations are compared in days, so say it in days: the raw stat is
	// seconds, and "avg_seed_time 661284 < 30" reads as a wrong comparison.
	if unit := numericFields[c.Field]; unit == "days" {
		if h, ok := numericValue(c.Field, unit, cur[c.Field]); ok {
			have = fmtDayCount(h) + " days"
		}
		if w, ok := thresholdValue(c.Field, unit, c.Value); ok {
			return fmt.Sprintf("%s %s %s %s days", c.Field, have, opSymbol(c.Op), fmtDayCount(w))
		}
	}
	return fmt.Sprintf("%s %s %s %s", c.Field, have, opSymbol(c.Op), c.Value)
}

// fmtHours renders a length of time to the hour, and to the day from two days.
func fmtHours(h float64) string {
	n, unit := math.Round(h), "hour"
	if n < 1 {
		return "less than an hour"
	}
	if n >= 48 {
		n, unit = math.Round(h/24), "day"
	}
	if n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%.0f %s", n, unit)
}

// fmtDayCount renders a day count for an alert line: whole days as they are,
// anything else to one decimal ("30", "7.7").
func fmtDayCount(days float64) string {
	if days == math.Trunc(days) {
		return strconv.FormatFloat(days, 'f', 0, 64)
	}
	return strconv.FormatFloat(days, 'f', 1, 64)
}

// formatDays rounds a standing-guard ETA to the nearest whole day — the
// underlying rate is noisy enough that fractional days would be false
// precision.
func formatDays(days float64) string {
	return strconv.Itoa(int(math.Round(days)))
}

// formatPct renders a standing-guard drop percentage to one decimal place.
func formatPct(pct float64) string {
	return strconv.FormatFloat(pct, 'f', 1, 64)
}

// conditionSep is the joiner between condition descriptions for a rule.
func conditionSep(rule models.AlertRule) string {
	if rule.Match == "any" {
		return " or "
	}
	return " and "
}

func opSymbol(op string) string {
	switch op {
	case "lt":
		return "<"
	case "lte":
		return "≤"
	case "gt":
		return ">"
	case "gte":
		return "≥"
	case "eq":
		return "="
	case "ne":
		return "≠"
	}
	return op
}
