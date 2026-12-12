// Package stats is the unified stats engine. It stores two layers per
// tracker — "api" and "scrape" — and merges them on read with one rule:
//
//	API always wins. Scrape only fills fields the API left absent or zero.
//
// This replaces v1's two-cache split (statsCache vs profileCache) that caused
// the same stat (e.g. bonus points) to show different values in different
// parts of the UI. The merge happens server-side; the frontend receives one
// combined map with per-field provenance.
package stats

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/parse"
	"github.com/Yata-Dash/Yata-Dash/internal/store"
)

// Engine persists stat layers and produces merged views.
type Engine struct {
	DB *store.DB
	// QUISeedMode returns the current Settings.QUISeedsizeMode ("off" |
	// "missing" | "prefer") — a callback so the engine needn't depend on
	// config and mode changes apply to the next Merged call immediately.
	// Nil is treated as "off": the qui layer is ignored entirely.
	QUISeedMode func() string
	// QUISeedTime returns the current Settings.QUISeedTimeEstimate. Nil is off.
	QUISeedTime func() bool
	// AccountPolicy returns the def-declared account rules for a tracker —
	// today just its inactivity deadline. A callback for the same reason
	// QUISeedMode is one: the engine deliberately doesn't depend on the defs
	// registry, and a def reload must apply to the next read without a
	// restart. Nil means no policy is known for any tracker, which is a
	// perfectly good state — the derived deadline is then simply omitted.
	AccountPolicy func(trackerID string) AccountPolicy
	// HnRHighlightDays returns Settings.HnRHighlightDays: how long a rise in a
	// lifetime hit and run count stays highlighted. Nil or 0 is the default.
	HnRHighlightDays func() int
}

// New creates an Engine.
func New(db *store.DB) *Engine { return &Engine{DB: db} }

// SaveAPI replaces the API layer for a tracker with a fresh fetch result.
// Meta keys (prefixed "_") are stripped.
func (e *Engine) SaveAPI(trackerID string, data map[string]any) error {
	return e.DB.ReplaceLayer(trackerID, string(models.SourceAPI), stripMeta(data), time.Now().UTC())
}

// SaveScrape replaces the scrape layer for a tracker with a fresh scrape result.
func (e *Engine) SaveScrape(trackerID string, data map[string]any) error {
	return e.DB.ReplaceLayer(trackerID, string(models.SourceScrape), stripMeta(data), time.Now().UTC())
}

// SaveManual replaces the manual (user-entered) layer. Pass an empty map to
// clear it. These values have the lowest merge priority — they only fill
// fields that neither the API nor a scrape provides (e.g. a join date the
// tracker's API never returns).
func (e *Engine) SaveManual(trackerID string, data map[string]any) error {
	return e.DB.ReplaceLayer(trackerID, string(models.SourceManual), stripMeta(data), time.Now().UTC())
}

// SaveQUI replaces the qui layer (what a linked qui instance worked out). Pass an empty map to clear it — done for every tracker qui no
// longer reports, so a stale value can't outlive its source. Where the layer
// sits in the merge is decided at read time by QUISeedMode, never here.
func (e *Engine) SaveQUI(trackerID string, data map[string]any) error {
	return e.DB.ReplaceLayer(trackerID, string(models.SourceQUI), stripMeta(data), time.Now().UTC())
}

// LayerUpdatedAt reports when a source last successfully wrote its layer (unix
// seconds; 0 = never). Errors read as "never" — the callers use this for
// display, where a missing timestamp shows as "—" and a bubbled error would
// only cost them the whole stats response.
func (e *Engine) LayerUpdatedAt(trackerID string, src models.Source) int64 {
	ts, err := e.DB.LayerUpdatedAt(trackerID, string(src))
	if err != nil {
		return 0
	}
	return ts
}

func stripMeta(data map[string]any) map[string]any {
	out := make(map[string]any, len(data))
	for k, v := range data {
		if strings.HasPrefix(k, "_") || v == nil {
			continue
		}
		out[k] = v
	}
	return out
}

// Merged returns the unified stats view for a tracker.
func (e *Engine) Merged(trackerID string) (models.MergedStats, error) {
	layers, err := e.DB.Layers(trackerID)
	if err != nil {
		return nil, err
	}
	out := models.MergedStats{}
	// Priority order: api > scrape > manual, with the qui layer slotted in by
	// the seedsize mode ("off" leaves it out entirely). Each layer only fills
	// fields a higher-priority layer left empty (or zero-ish). qui never
	// outranks the tracker's own API in any mode — the tracker's number is
	// the truth; qui's is a client-side estimate.
	priority := []models.Source{models.SourceAPI, models.SourceScrape, models.SourceManual}
	if e.QUISeedMode != nil {
		switch e.QUISeedMode() {
		case "missing": // fills only what both API and scrape lack
			priority = []models.Source{models.SourceAPI, models.SourceScrape, models.SourceQUI, models.SourceManual}
		case "prefer": // beats scrapes, still loses to the API
			priority = []models.Source{models.SourceAPI, models.SourceQUI, models.SourceScrape, models.SourceManual}
		}
	}
	priority = demoteStaleAPI(priority, layers, time.Now())
	// The qui problem counts (qui_unregistered and kin) live only in the qui
	// layer and belong to no other source, so the seedsize mode — which is
	// about whether qui's SEED SIZE may stand in for a tracker's — has no say
	// over them. With the layer otherwise excluded, they are read on their own.
	quiIncluded := false
	for _, src := range priority {
		quiIncluded = quiIncluded || src == models.SourceQUI
	}
	if !quiIncluded {
		for field, fv := range layers[string(models.SourceQUI)] {
			if strings.HasPrefix(field, "qui_") && present(fv.Value) {
				out[field] = models.StatField{Value: fv.Value, Source: models.SourceQUI, UpdatedAt: fv.UpdatedAt}
			}
		}
	}
	for _, src := range priority {
		for field, fv := range layers[string(src)] {
			if !reported(src, fv.Value) {
				continue
			}
			if src == models.SourceQUI && field == "avg_seed_time" {
				continue // not the seedsize mode's to place: below
			}
			if existing, ok := out[field]; ok && meaningful(existing.Value) {
				// A higher-priority layer already gave a substantive answer.
				// A zero-ish one does NOT close the question: some APIs return
				// 0 for fields they simply don't populate, and a scrape that
				// can read a real number is the better evidence. The zero is
				// still SHOWN when nothing else has the field — which is the
				// whole point of accepting it above.
				continue
			}
			out[field] = models.StatField{Value: fv.Value, Source: src, UpdatedAt: fv.UpdatedAt}
		}
	}
	// Below everything else, a value typed in included: it is an estimate.
	if fv, ok := layers[string(models.SourceQUI)]["avg_seed_time"]; ok && e.QUISeedTime != nil && e.QUISeedTime() {
		if cur, ok := out["avg_seed_time"]; !ok || !meaningful(cur.Value) {
			out["avg_seed_time"] = models.StatField{Value: fv.Value, Source: models.SourceQUI, UpdatedAt: fv.UpdatedAt}
		}
	}
	// Derived last: these read the MERGED timestamp, not one layer's, so a
	// login time from any source — including the user's own "I've logged in" —
	// drives them identically, and last_login needs no special case in the
	// merge above.
	e.deriveAccountFields(trackerID, out, time.Now().UTC())
	e.deriveHnRFields(trackerID, out, time.Now().UTC())
	// Time-bound fields expire on read, whichever layer supplied them — a
	// layer whose source has stopped running is otherwise frozen (events.go).
	expireStaleEvents(out, time.Now())
	return out, nil
}

// APIStaleAfter is how long a tracker's API may go without returning data
// before a working profile scrape is allowed to outrank it.
//
// The API normally wins outright, and should: it's the tracker's own number,
// where a scrape is a reading of a page. But "normally" assumed the API keeps
// answering. When it stops — a fork breaking its /api/user, a key silently
// losing scope — the layer just sits there, and every refresh kept serving
// values from whenever it last worked while a scrape ran successfully minutes
// ago. A week-old ratio presented as current is worse than a slightly less
// authoritative one that's actually true.
//
// Three days is deliberately generous. It's far longer than any refresh
// interval, so a brief outage or a night of timeouts never moves anything, and
// short enough that nobody stares at week-old numbers. The moment the API
// succeeds again its layer is rewritten with a fresh timestamp and it wins
// immediately — there is no hysteresis to unwind and no state to reset.
const APIStaleAfter = 3 * 24 * time.Hour

// demoteStaleAPI moves the API below the scrape in the merge order when the
// API has gone stale AND the scrape has something newer to offer.
//
// Both halves are required. Staleness alone isn't enough: if the scrape is
// older still (or absent), promoting it would swap old data for older, so the
// order is left exactly as it was. Nothing else moves — manual stays the last
// resort, and qui keeps whatever slot its seedsize mode gave it.
//
// The swap is invisible except where it should be visible: each field records
// the source it actually came from, so the provenance dots and their tooltips
// switch to "scrape" on their own.
func demoteStaleAPI(priority []models.Source, layers map[string]map[string]store.FieldValue, now time.Time) []models.Source {
	api, scrape := layerStamp(layers[string(models.SourceAPI)]), layerStamp(layers[string(models.SourceScrape)])
	if api == 0 || scrape <= api || now.Sub(time.Unix(api, 0)) <= APIStaleAfter {
		return priority
	}
	out := make([]models.Source, 0, len(priority))
	for _, src := range priority {
		switch src {
		case models.SourceAPI:
			continue // re-inserted after the scrape below
		case models.SourceScrape:
			out = append(out, models.SourceScrape, models.SourceAPI)
		default:
			out = append(out, src)
		}
	}
	return out
}

// layerStamp is when a layer was last written — its newest field timestamp.
// ReplaceLayer stamps every field in one go, so they agree; taking the max
// keeps this honest if that ever stops being true. 0 = the layer has no data.
func layerStamp(layer map[string]store.FieldValue) int64 {
	var newest int64
	for _, fv := range layer {
		if fv.UpdatedAt > newest {
			newest = fv.UpdatedAt
		}
	}
	return newest
}

// meaningful reports whether a stored value carries real data. Empty strings
// and zero-ish placeholders don't beat a value from the other layer.
// reported reports whether a layer actually ANSWERED for this field, which
// decides both "may this value be used" and "has a higher layer already
// spoken". The answer depends on where the value came from, because a zero
// means different things from different sources.
//
// From an API (or a value the user typed, or one qui computed), a zero is the
// tracker's own answer: nought uploads approved, nothing seeding. Dropping it
// showed those stats as "—" — unknown — on trackers that had told us plainly
// they were zero, which reads as Yata failing rather than as a real number.
//
// From a SCRAPE it stays an absence. A profile page renders a stat it doesn't
// have as "0" or "0 B" just as readily as a genuine nought, and there is no
// way to tell them apart from the page alone; treating those as answers would
// let a page that has lost a stat mask a lower layer that still knows it
// (see the qui seed-size test, where a scraped "0 B" must yield to qui).
func reported(src models.Source, v any) bool {
	if src == models.SourceScrape {
		return meaningful(v)
	}
	return present(v)
}

// zeroBytesRe matches a size of nothing, spaced or not: "0 B", "0B", "0.00B".
var zeroBytesRe = regexp.MustCompile(`(?i)^0+(\.0+)?\s*B$`)

// meaningful is the conservative reading, used for scraped values: a zero is
// indistinguishable from a stat the page didn't render, so it counts as no
// answer at all.
func meaningful(v any) bool {
	switch val := v.(type) {
	case nil:
		return false
	case string:
		s := strings.TrimSpace(val)
		return s != "" && s != "0" && !zeroBytesRe.MatchString(s) && s != "—"
	default:
		return true
	}
}

// present is the literal reading: only a missing, blank or dashed value is an
// absence. Zero is a number like any other.
func present(v any) bool {
	switch val := v.(type) {
	case nil:
		return false
	case string:
		s := strings.TrimSpace(val)
		return s != "" && s != "—"
	default:
		return true
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// History
// ─────────────────────────────────────────────────────────────────────────────

// numericExtractors defines which merged fields are recorded as history and
// how each is converted to a number. Sizes are recorded in GiB, durations in
// seconds.
var numericExtractors = map[string]func(any) (float64, bool){
	"uploaded":         sizeGiB,
	"downloaded":       sizeGiB,
	"total_transfer":   sizeGiB,
	"buffer":           sizeGiB,
	"seed_size":        sizeGiB,
	"ratio":            numeric,
	"seeding":          numeric,
	"leeching":         numeric,
	"hit_and_runs":     numeric,
	"bonus_points":     numeric,
	"seeding_points":   numeric, // NexusPHP's promotion currency (做种积分)
	"uploads_approved": numeric,
	"avg_seed_time":    duration,
	"total_seedtime":   duration,
}

func sizeGiB(v any) (float64, bool) {
	s, ok := v.(string)
	if !ok {
		return 0, false
	}
	g := parse.SizeToGiB(s)
	if g == nil {
		return 0, false
	}
	return *g, true
}

func numeric(v any) (float64, bool) {
	switch val := v.(type) {
	case float64:
		return val, true
	case int:
		return float64(val), true
	case string:
		f := parse.AnyFloat(val)
		return f, strings.TrimSpace(val) != ""
	}
	return 0, false
}

func duration(v any) (float64, bool) {
	switch val := v.(type) {
	case float64:
		return val, val > 0
	case string:
		sec := parse.SeedTimeToSeconds(val)
		if sec == nil {
			return 0, false
		}
		return *sec, true
	}
	return 0, false
}

// NumericSnapshot converts a merged view's recordable fields to numbers using
// the same rules as history (sizes in GiB, durations in seconds). Shared by
// history recording and the read-only /api/summary endpoint so integrations
// see exactly the numbers the charts are built from.
func NumericSnapshot(merged models.MergedStats) map[string]float64 {
	fields := map[string]float64{}
	for field, extract := range numericExtractors {
		sf, ok := merged[field]
		if !ok {
			continue
		}
		// A non-finite ratio (downloaded=0 → parse.AnyFloat("Infinity") = +Inf)
		// isn't a chartable number — skip it rather than poison the history
		// table with a value that later breaks json.Encode on read.
		if n, ok := extract(sf.Value); ok && !math.IsInf(n, 0) && !math.IsNaN(n) {
			fields[field] = n
		}
	}
	return fields
}

// RecordHistory snapshots the numeric fields of a merged view into both the
// fine-grained history table (48h sparklines) and the daily rollup table
// (stable long-term growth rates for trend projections).
func (e *Engine) RecordHistory(trackerID string, merged models.MergedStats) error {
	fields := NumericSnapshot(merged)
	if len(fields) == 0 {
		return nil
	}
	now := time.Now().UTC()
	if err := e.DB.AddHistory(trackerID, now, fields); err != nil {
		return err
	}
	return e.DB.RecordDaily(trackerID, now, fields)
}

// ─────────────────────────────────────────────────────────────────────────────
// Growth rates (per-day) — the single source of trend projections, shared by
// the Pathways view and the dashboard target ETAs.
// ─────────────────────────────────────────────────────────────────────────────

const (
	// rateDailyWindowDays: how far back the stable (daily-rollup) rate looks.
	// Averages over up to two weeks so one slow day can't skew the estimate.
	rateDailyWindowDays = 14
	// rateFineWindowDays / rateFineMinSpanSec: early fallback before two daily
	// rollups exist, so a fresh tracker still projects within a few hours.
	rateFineWindowDays = 7
	rateFineMinSpanSec = 3 * 3600

	// bufferNoiseFloor / ratioNoiseFloor: minimum |rate| considered real
	// movement rather than measurement noise, for the two signed-rate fields.
	// Ratio moves in hundredths, not GiB, so it needs a much finer floor.
	bufferNoiseFloor = 0.01
	ratioNoiseFloor  = 0.001

	// dropWindowDays / dropMinSpanSec: the standing-guard drop-% window — a
	// stat's oldest point within the last week vs its newest, requiring at
	// least a day of span so a young tracker stays silent instead of noisy.
	dropWindowDays = 7
	dropMinSpanSec = 24 * 3600
)

// GrowthRates returns per-day growth for projectable fields (uploaded,
// downloaded, buffer, seed_size in GiB; bonus_points, uploads_approved raw).
// Prefers the daily-rollup average; falls back to fine history for a
// brand-new tracker. A field with no (positive) measurable growth is omitted —
// a flat stat can't be projected. Buffer is the one signed exception: it can
// legitimately shrink (heavy downloading), and a negative rate is exactly what
// the hover should show; it is never used for ETA projection.
func (e *Engine) GrowthRates(trackerID string) map[string]float64 {
	byDay, byFine := e.rateHistory(trackerID, growthFineFields)

	out := map[string]float64{}
	for _, f := range growthFields {
		// Daily rollups need ≥1 day between samples; fine history ≥3h.
		if r, ok := rateFromPoints(byDay[f], 86400); ok {
			out[f] = r
		} else if r, ok := rateFromPoints(byFine[f], rateFineMinSpanSec); ok {
			out[f] = r
		}
	}
	if r, ok := signedRatePerDay(byDay, byFine, "buffer", bufferNoiseFloor); ok {
		out["buffer"] = r
	}
	return out
}

// DeclineSignals are per-day/windowed decline measurements for the alert
// engine's standing guards. Nil pointer = no measurable signal (not enough
// history, or the stat isn't moving in the guarded direction).
type DeclineSignals struct {
	RatioPerDay       *float64 // signed ratio change per day (14d daily window, fine fallback)
	BufferPerDay      *float64 // signed GiB/day (same computation GrowthRates uses)
	SeedSizeDrop7dPct *float64 // % drop vs the oldest point in the last 7d (>=24h span required)
	SeedingDrop7dPct  *float64 // same for the seeding count
}

// DeclineSignals computes the standing-guard trend signals from the same
// queries GrowthRates uses (see rateHistory), not one query per signal.
func (e *Engine) DeclineSignals(trackerID string) DeclineSignals {
	now := time.Now().UTC()
	byDay, byFine := e.rateHistory(trackerID, declineFineFields)

	var out DeclineSignals
	if r, ok := signedRatePerDay(byDay, byFine, "ratio", ratioNoiseFloor); ok {
		out.RatioPerDay = &r
	}
	if r, ok := signedRatePerDay(byDay, byFine, "buffer", bufferNoiseFloor); ok {
		out.BufferPerDay = &r
	}

	// Truncate to UTC midnight before subtracting whole days: history_daily
	// buckets are UTC days (see utcDay), so a plain "now minus 7×24h" would
	// include or exclude the 7-day-old bucket depending on the time of day.
	// Each daily sample time falls inside its own day, so a midnight cut works.
	dropSince := now.Truncate(24*time.Hour).AddDate(0, 0, -dropWindowDays)
	if p, ok := dropPct(windowed(byDay["seed_size"], dropSince), byFine["seed_size"]); ok {
		out.SeedSizeDrop7dPct = &p
	}
	if p, ok := dropPct(windowed(byDay["seeding"], dropSince), byFine["seeding"]); ok {
		out.SeedingDrop7dPct = &p
	}
	return out
}

// Fields each caller reads, so the fine-history lookup fetches only those.
// growthFields are positive-only; growthFineFields adds the signed buffer.
var (
	growthFields      = []string{"uploaded", "downloaded", "seed_size", "bonus_points", "seeding_points", "uploads_approved"}
	growthFineFields  = append(append([]string{}, growthFields...), "buffer")
	declineFineFields = []string{"ratio", "buffer", "seed_size", "seeding"}
)

// rateHistory returns, by field, the daily rollups (at real sample times)
// and just the oldest and newest fine points. The rate maths only reads a
// series' two ends, so this avoids loading a week of 15-minute samples.
func (e *Engine) rateHistory(trackerID string, fineFields []string) (byDay, byFine map[string][]store.HistoryPoint) {
	now := time.Now().UTC()
	daily, _ := e.DB.DailySamplesSince(trackerID, now.AddDate(0, 0, -rateDailyWindowDays))
	byFine, _ = e.DB.FieldEndpointsSince(trackerID, fineFields, now.Add(-rateFineWindowDays*24*time.Hour))
	return groupByField(daily), byFine
}

// windowed filters an oldest-first point slice down to those recorded at or
// after since.
func windowed(points []store.HistoryPoint, since time.Time) []store.HistoryPoint {
	cut := since.Unix()
	for i, p := range points {
		if p.RecordedAt >= cut {
			return points[i:]
		}
	}
	return nil
}

// dropPct computes a decline % from oldest→newest, preferring the (already
// 7d-windowed) daily points and falling back to fine history for a tracker
// too young to have daily rollups yet.
func dropPct(daily, fine []store.HistoryPoint) (float64, bool) {
	if p, ok := dropPctFromPoints(daily); ok {
		return p, true
	}
	return dropPctFromPoints(fine)
}

// dropPctFromPoints is dropPct's single-slice math: baseline (oldest) must be
// positive and the span must cover at least a day, or the tracker is too
// young/thin to trust. Growth (a negative "drop") is nil, never a negative
// percentage.
func dropPctFromPoints(points []store.HistoryPoint) (float64, bool) {
	if len(points) < 2 {
		return 0, false
	}
	first, last := points[0], points[len(points)-1]
	if last.RecordedAt-first.RecordedAt < dropMinSpanSec || first.Value <= 0 {
		return 0, false
	}
	drop := (first.Value - last.Value) / first.Value * 100
	return drop, drop > 0
}

func groupByField(points []store.HistoryPoint) map[string][]store.HistoryPoint {
	out := map[string][]store.HistoryPoint{}
	for _, p := range points {
		out[p.Field] = append(out[p.Field], p)
	}
	return out
}

// rateFromPoints computes per-day growth from the oldest and newest points.
// Points are assumed ordered oldest→newest. Returns ok=false when the span is
// under minSpanSec or growth is non-positive (a flat/declining stat).
func rateFromPoints(points []store.HistoryPoint, minSpanSec int64) (float64, bool) {
	r, ok := spanRate(points, minSpanSec)
	return r, ok && r > 0
}

// signedRateFromPoints is the signed-rate variant for fields that can
// legitimately shrink (buffer, ratio): negative rates pass through, only
// near-flat movement (|r| < floor — measurement noise) is omitted.
func signedRateFromPoints(points []store.HistoryPoint, minSpanSec int64, floor float64) (float64, bool) {
	r, ok := spanRate(points, minSpanSec)
	return r, ok && math.Abs(r) >= floor
}

// signedRatePerDay is the shared daily-preferred/fine-fallback signed-rate
// lookup: GrowthRates' buffer entry and DeclineSignals' ratio/buffer signals
// both project a field's per-day trend the same way, only the noise floor
// differs.
func signedRatePerDay(byDay, byFine map[string][]store.HistoryPoint, field string, floor float64) (float64, bool) {
	if r, ok := signedRateFromPoints(byDay[field], 86400, floor); ok {
		return r, true
	}
	return signedRateFromPoints(byFine[field], rateFineMinSpanSec, floor)
}

// spanRate is the shared oldest→newest per-day delta (no sign filtering).
func spanRate(points []store.HistoryPoint, minSpanSec int64) (float64, bool) {
	if len(points) < 2 {
		return 0, false
	}
	first, last := points[0], points[len(points)-1]
	span := last.RecordedAt - first.RecordedAt
	if span < minSpanSec {
		return 0, false
	}
	return (last.Value - first.Value) / (float64(span) / 86400), true
}

// PruneHistory removes points older than the retention window.
func (e *Engine) PruneHistory(retention time.Duration) error {
	return e.DB.PruneHistory(time.Now().UTC().Add(-retention))
}

// String renders a stat value for logs/debugging.
func String(v any) string { return fmt.Sprintf("%v", v) }
