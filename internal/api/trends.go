// trends.go computes the standing-guard TrendContext used by alert rule
// evaluation — refreshTracker's Evaluate/EvaluateEvent/EvaluateTargets calls,
// the notifications dry-run handler, and Announce all build it through
// buildTrendContext so the ETA/drop-% math lives in exactly one place.
package api

import (
	"math"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/notify"
	"github.com/Yata-Dash/Yata-Dash/internal/parse"
	"github.com/Yata-Dash/Yata-Dash/internal/scrape"
)

// buildTrendContext computes tracker t's standing-guard signals from its
// decline signals plus its current merged stats. Skips the DeclineSignals
// history query entirely when there are no alert rules configured — a cheap
// no-op for the common case of an install with no alerts. rates is the
// SAME GrowthRates result the caller already computed for this refresh pass
// (resp.Rates in refreshTracker) — never re-queried here, so a rule mixing
// goal_behind_pace with anything else sees numbers from one calculation.
func buildTrendContext(d *Deps, t models.Tracker, merged models.MergedStats, rates map[string]float64) notify.TrendContext {
	if len(d.Cfg.Notifications().Rules) == 0 {
		return notify.TrendContext{}
	}
	signals := d.Stats.DeclineSignals(t.ID)

	tc := notify.TrendContext{
		RatioMinEtaDays:   ratioEtaDays(mergedFieldString(merged, "ratio"), requiredRatio(d, t, merged), signals.RatioPerDay),
		BufferZeroEtaDays: bufferZeroEtaDays(mergedFieldString(merged, "buffer"), signals.BufferPerDay),
		SeedSizeDropPct:   signals.SeedSizeDrop7dPct,
		SeedingDropPct:    signals.SeedingDrop7dPct,
		GoalsBehind:       goalsBehindLabels(withResolvedTargets(d, t), merged, rates, time.Now()),
	}
	addScrapeSignals(d, t, &tc)
	addProwlarrSignal(d, t, &tc)
	return tc
}

// buildTrendContextFor is buildTrendContext without the stats/rates arguments,
// for callers (and tests) that only need the scrape signals.
func buildTrendContextFor(d *Deps, t models.Tracker) notify.TrendContext {
	var tc notify.TrendContext
	addScrapeSignals(d, t, &tc)
	return tc
}

// addScrapeSignals fills the two conditions that were header banners: at the
// daily scrape limit, and session cookie expired.
//
// Read here rather than from /api/scrape-status because that endpoint answers
// the browser; the engine needs the same facts on the server, for the same
// tracker, in the same pass that evaluates its rules.
func addScrapeSignals(d *Deps, t models.Tracker, tc *notify.TrendContext) {
	rs := d.Reg.ResolveScrape(t.URL, t.Type)
	// Only meaningful where scraping is possible at all — a tracker that is
	// never scraped can neither hit a cap nor have a cookie go stale, and
	// reporting either would be a warning about something Yata does not do.
	//
	// The def's own two flags are not the whole list. An opted-out tracker, a
	// global API-only mode and a per-tracker API-only override each stop
	// scraping just as completely. ScrapeLimited was already safe by accident
	// — scrape.Evaluate returns a different reason for those — but the cookie
	// check reads stored health directly, so a record left over from before
	// scraping was turned off would raise "cookie expired" about scrapes that
	// no longer happen.
	if rs.SkipHTMLScrape || rs.DisableScraping || rs.OptedOut ||
		d.Cfg.Settings().APIOnlyMode || t.APIOnly {
		return
	}
	if pol := scrape.Evaluate(d.Cfg.Settings(), t, rs, d.DB, time.Now()); !pol.Allowed && pol.Reason == "daily_limit" {
		tc.ScrapeLimited = true
	}
	if h, err := d.DB.GetScrapeHealth(t.ID); err == nil && !h.LastOK && cookieExpired(h) {
		tc.CookieExpiredKind = h.LastKind
	}
}

// requiredRatio is the ratio the account has to keep: the one the tracker
// reports for it where it does (Gazelle works it out per account), else the
// def's. 0 = not known. The dashboard's ratio colours use the same rule.
func requiredRatio(d *Deps, t models.Tracker, merged models.MergedStats) float64 {
	if own, ok := parseRatioValue(mergedFieldString(merged, "required_ratio")); ok && own > 0 && !math.IsInf(own, 1) {
		return own
	}
	if td, ok := d.Reg.TrackerByURL(t.URL); ok && td.Rules != nil {
		return td.Rules.MinRatio
	}
	return 0
}

// ratioEtaDays is the ratio_min_eta_days math: days until the current ratio
// crosses minRatio at ratioPerDay's signed rate. nil when there's no known
// minimum, no measurable decline, or the ratio can't be read as a plain
// number (curRaw's "Infinity" sentinel means it never crosses anything).
// current already at/past the minimum reports 0, not nil — the guard is
// already true, and 0 reads correctly against any lte/lt/eq threshold.
func ratioEtaDays(curRaw string, minRatio float64, ratioPerDay *float64) *float64 {
	if minRatio <= 0 || ratioPerDay == nil || *ratioPerDay >= 0 {
		return nil
	}
	cur, ok := parseRatioValue(curRaw)
	if !ok || math.IsInf(cur, 1) {
		return nil
	}
	eta := 0.0
	if cur > minRatio {
		eta = (cur - minRatio) / -*ratioPerDay
	}
	return &eta
}

// bufferZeroEtaDays is the buffer_zero_eta_days math: days until the current
// buffer (GiB) reaches 0 at bufferPerDay's signed rate. nil when there's no
// measurable shrink or no positive current buffer to project from.
func bufferZeroEtaDays(bufferRaw string, bufferPerDay *float64) *float64 {
	if bufferPerDay == nil || *bufferPerDay >= 0 {
		return nil
	}
	buf := parse.SizeToGiB(bufferRaw)
	if buf == nil || *buf <= 0 {
		return nil
	}
	eta := *buf / -*bufferPerDay
	return &eta
}

// trendFnFor builds the trendFn closure Announce/DryRun call per tracker ID —
// shared so both call sites (internal/api/notifications.go) construct the
// TrendContext identically to refreshTracker, including fetching rates the
// same way (GrowthRates) rather than leaving goal pacing signal-less.
func trendFnFor(d *Deps) func(string) notify.TrendContext {
	return func(id string) notify.TrendContext {
		t, ok := d.Cfg.Tracker(id)
		if !ok {
			return notify.TrendContext{}
		}
		m, _ := d.Stats.Merged(id)
		rates := d.Stats.GrowthRates(id)
		return buildTrendContext(d, t, m, rates)
	}
}
