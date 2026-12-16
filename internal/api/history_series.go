package api

// History series endpoint — the data feed for the History/Growth view
// (HISTORY_VIEW_PLAN.md §3.2), the top aggregate cards, and the Tracker
// Detail page. The legacy /api/history list endpoint has been retired.

import (
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/store"
)

// uptimeField is a SYNTHETIC series: daily connection uptime, assembled here
// from connection_daily rather than read from history_daily like every other
// field. Keeping it out of history_daily is deliberate — that table's field
// names populate the stat lists, target pickers and alert conditions, and
// "uptime" belongs in none of them. So it is only ever emitted when a caller
// asks for it by name; an unfiltered request ("every recorded field") means
// recorded stats, not this.
const uptimeField = "uptime"

// seriesRange describes the window the response covers.
type seriesRange struct {
	From        int64  `json:"from"`
	To          int64  `json:"to"`
	Granularity string `json:"granularity"` // fine | daily
}

// historySeries is one tracker/field line: lean [unixSec, value] tuples so
// long ranges with many trackers stay a small payload.
type historySeries struct {
	TrackerID string       `json:"tracker_id"`
	Field     string       `json:"field"`
	Unit      string       `json:"unit"` // GiB | count | ratio | seconds — drives axis formatting
	Points    [][2]float64 `json:"points"`
}

// rangeWindows maps the supported range keys to a lookback duration.
// 0 = everything retained ("all").
var rangeWindows = map[string]time.Duration{
	"48h":  48 * time.Hour,
	"7d":   7 * 24 * time.Hour,
	"14d":  14 * 24 * time.Hour,
	"30d":  30 * 24 * time.Hour,
	"90d":  90 * 24 * time.Hour,
	"365d": 365 * 24 * time.Hour,
	"all":  0,
}

// fieldUnit classifies a recorded field for axis formatting (mirrors the
// units used by stats.RecordHistory's extractors).
func fieldUnit(field string) string {
	switch field {
	case "uploaded", "downloaded", "total_transfer", "buffer", "seed_size":
		return "GiB"
	case "ratio":
		return "ratio"
	case "avg_seed_time", "total_seedtime":
		return "seconds"
	case uptimeField:
		return "percent"
	default:
		return "count"
	}
}

// uptimeSeries builds one percent-valued series per tracker from the daily
// connection rollups, oldest first.
//
// Days with NO contact attempt are left out rather than plotted as 0: a paused
// tracker, or one added mid-window, has no uptime to report, and drawing that
// as a 0% day would invent an outage that never happened. The gap in the line
// says "not contacted" — which is the truth.
//
// Granularity is ignored: connection_daily is per-UTC-day and there is no finer
// record, so a 48h range shows two points rather than a smoother version of the
// same thing.
func uptimeSeries(d *Deps, trackerIDs []string, since time.Time) []*historySeries {
	days, err := d.DB.ConnectionDaily(trackerIDs, since)
	if err != nil {
		return nil
	}
	byID := map[string]*historySeries{}
	var order []string
	for _, c := range days {
		u := c.Uptime()
		if u < 0 {
			continue
		}
		s := byID[c.TrackerID]
		if s == nil {
			s = &historySeries{
				TrackerID: c.TrackerID,
				Field:     uptimeField,
				Unit:      fieldUnit(uptimeField),
				Points:    [][2]float64{},
			}
			byID[c.TrackerID] = s
			order = append(order, c.TrackerID)
		}
		// c.Day is UTC midnight, so the point lands at the start of the day it
		// summarises — the same convention the daily stat rollups use.
		s.Points = append(s.Points, [2]float64{float64(c.Day), u * 100})
	}
	out := make([]*historySeries, 0, len(order))
	for _, id := range order {
		out = append(out, byID[id])
	}
	return out
}

// seriesOutage is a stretch in which a tracker couldn't be reached and so
// recorded no history: a chart's line runs straight across it.
type seriesOutage struct {
	TrackerID string `json:"tracker_id"`
	From      int64  `json:"from"`   // may be before the window opens
	To        int64  `json:"to"`     // the window's end when it is still down
	Kind      string `json:"kind"`   // the event kind it comes from: connection_api | connection_scrape
	Reason    string `json:"reason"` // the error kind it began with
}

// seriesOutages pairs the connection events since `since` into outages, with
// any that was already under way then.
// Only the channel a tracker's history comes from counts: a dead API records
// nothing even while the profile scrape still works, and the scrape matters
// only where there is no API.
func seriesOutages(d *Deps, trackerIDs []string, events []store.TrackerEvent, since, now time.Time) []seriesOutage {
	out := []seriesOutage{}
	channels := []string{connectionKind("api"), connectionKind("scrape")}
	before, err := d.DB.LastEventsBefore(trackerIDs, channels, since)
	if err != nil {
		return out
	}

	channel := map[string]string{}
	open := map[string]seriesOutage{}
	var order []string // of the open ones, so the result doesn't follow map order
	for _, e := range append(before, events...) {
		ch, ok := channel[e.TrackerID]
		if !ok {
			ch = channels[0]
			if t, found := d.Cfg.Tracker(e.TrackerID); found && d.Reg.APIKind(t.URL, t.Type) == "none" {
				ch = channels[1]
			}
			channel[e.TrackerID] = ch
		}
		if e.Kind != ch {
			continue
		}
		o, down := open[e.TrackerID]
		switch reason, failed := strings.CutPrefix(e.Detail, "down:"); {
		case failed && !down: // a later failure of another kind is the same outage
			open[e.TrackerID] = seriesOutage{TrackerID: e.TrackerID, From: e.At, Kind: ch, Reason: reason}
			order = append(order, e.TrackerID)
		case !failed && down:
			o.To = e.At
			if o.To > o.From {
				out = append(out, o)
			}
			delete(open, e.TrackerID)
		}
	}
	for _, id := range order {
		o, down := open[id]
		if !down {
			continue
		}
		delete(open, id)
		// Still down, or Yata stopped trying: a disabled tracker isn't down
		// for every day since.
		o.To = now.Unix()
		if day, err := d.DB.LastContactDay(id); err == nil {
			o.To = min(o.To, day+24*60*60)
		}
		if o.To > o.From {
			out = append(out, o)
		}
	}
	return out
}

// rankField asks for how long each rank has been held, which comes as its own
// `ranks` list rather than a series (see rankStints). Like uptime, only when
// it is named.
const rankField = "rank"

// rankStint is one stretch of an account's time in one rank.
type rankStint struct {
	TrackerID string `json:"tracker_id"`
	Rank      string `json:"rank"`
	From      int64  `json:"from"`
	To        int64  `json:"to"` // now, for the rank it holds
	// AtLeast marks a stint already under way when the tracker's history begins.
	AtLeast bool `json:"at_least"`
	// AtMost marks a stint a change of rank Yata never saw cuts into: the rank
	// began somewhere inside it.
	AtMost bool `json:"at_most"`
}

// rankStints works out each tracker's time in its ranks from every recorded
// change of rank, oldest first.
func rankStints(d *Deps, trackerIDs []string, now time.Time) []rankStint {
	out := []rankStint{}
	changes, err := d.DB.EventsOfKind(trackerIDs, "group_change")
	if err != nil {
		return out
	}
	byID := map[string][]store.TrackerEvent{}
	for _, e := range changes {
		byID[e.TrackerID] = append(byID[e.TrackerID], e)
	}
	if len(trackerIDs) == 0 {
		for _, t := range d.Cfg.Trackers() {
			trackerIDs = append(trackerIDs, t.ID)
		}
	}
	for _, id := range trackerIDs {
		from, err := d.DB.FirstRecordedAt(id)
		if err != nil || from == 0 {
			continue
		}
		atLeast, atMost := true, false
		// Named for the rank it ends with: a change Yata never saw leaves the
		// start of a stint wrong, not its end, so that stint is only an upper bound.
		held := func(rank string, to int64) {
			if rank = strings.TrimSpace(rank); rank != "" && to > from {
				out = append(out, rankStint{TrackerID: id, Rank: rank, From: from, To: to, AtLeast: atLeast, AtMost: atMost})
			}
			from, atLeast, atMost = to, false, false
		}
		// missed: the rank left isn't the one last seen arrived at.
		missed := func(last, rank string) bool {
			return last != "" && !strings.EqualFold(strings.TrimSpace(last), strings.TrimSpace(rank))
		}
		last := ""
		for _, e := range byID[id] {
			old, rank, ok := strings.Cut(e.Detail, "→")
			if !ok {
				continue
			}
			atMost = missed(last, old)
			held(old, e.At)
			last = rank
		}
		if rank := mergedString(d, id, "group"); rank != "" {
			atMost = missed(last, rank)
			last = rank
		}
		held(last, now.Unix())
	}
	return out
}

// csvParam splits a comma-separated query param into trimmed non-empty parts.
func csvParam(r *http.Request, key string) []string {
	raw := r.URL.Query().Get(key)
	if raw == "" {
		return nil
	}
	var out []string
	for _, p := range strings.Split(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// GET /api/history/series?trackers=a,b&fields=uploaded,ratio&range=90d&granularity=auto
//
// Returns per-tracker per-field series over the requested window. The server
// picks the table: fine points (5-min cadence, 14-day retention) for short
// ranges, daily rollups beyond — so payloads stay bounded however long the
// range. Omitted trackers/fields = no filter (all recorded). An opted-out
// tracker's history is never returned, asked for or not.
func getHistorySeries(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rangeKey := r.URL.Query().Get("range")
		window, ok := rangeWindows[rangeKey]
		if !ok {
			rangeKey, window = "30d", rangeWindows["30d"]
		}

		now := time.Now().UTC()
		since := time.Unix(0, 0)
		if window > 0 {
			since = now.Add(-window)
		}

		// fine only has 14 days — auto uses it for short ranges (intraday
		// smoothness), daily beyond (long-range trends).
		gran := r.URL.Query().Get("granularity")
		if gran != "fine" && gran != "daily" {
			gran = "daily"
			if window > 0 && window <= 14*24*time.Hour {
				gran = "fine"
			}
		}

		trackers := csvParam(r, "trackers")
		fields := csvParam(r, "fields")
		hiddenList := hiddenIDs(d)
		hidden := func(trackerID string) bool { return slices.Contains(hiddenList, trackerID) }

		var points []store.HistoryPoint
		var err error
		if gran == "fine" {
			points, err = d.DB.SeriesFine(trackers, fields, since)
		} else {
			points, err = d.DB.SeriesDaily(trackers, fields, since)
		}
		if err != nil {
			jsonError(w, "store_error", http.StatusInternalServerError)
			return
		}

		// Group into series. Points arrive oldest-first, so each series'
		// tuple list is already sorted.
		byKey := map[[2]string]*historySeries{}
		var order [][2]string
		for _, p := range points {
			// Guards against +Inf/NaN rows written before the NumericSnapshot
			// sanitization existed (a downloaded=0 ratio) — undecodable by
			// json.Encode, so a single old row would 500 the whole response.
			if math.IsInf(p.Value, 0) || math.IsNaN(p.Value) || hidden(p.TrackerID) {
				continue
			}
			k := [2]string{p.TrackerID, p.Field}
			s := byKey[k]
			if s == nil {
				s = &historySeries{
					TrackerID: p.TrackerID,
					Field:     p.Field,
					Unit:      fieldUnit(p.Field),
					Points:    [][2]float64{},
				}
				byKey[k] = s
				order = append(order, k)
			}
			s.Points = append(s.Points, [2]float64{float64(p.RecordedAt), p.Value})
		}
		series := make([]*historySeries, 0, len(order))
		for _, k := range order {
			series = append(series, byKey[k])
		}

		// Connection uptime rides along only when named — see uptimeField.
		if slices.Contains(fields, uptimeField) {
			uptime := uptimeSeries(d, trackers, since)
			series = append(series, slices.DeleteFunc(uptime, func(s *historySeries) bool { return hidden(s.TrackerID) })...)
		}

		// Point-in-time events (group changes, connection up/down) for the same
		// trackers/window — the History view draws these as timeline markers and
		// the Detail page lists them.
		events, _ := d.DB.EventsSince(trackers, since)
		outages := seriesOutages(d, trackers, events, since, now)
		events = slices.DeleteFunc(events, func(e store.TrackerEvent) bool { return hidden(e.TrackerID) })
		if events == nil {
			events = []store.TrackerEvent{}
		}

		resp := map[string]any{
			"range": seriesRange{
				From:        since.Unix(),
				To:          now.Unix(),
				Granularity: gran,
			},
			"series":  series,
			"events":  events,
			"outages": slices.DeleteFunc(outages, func(o seriesOutage) bool { return hidden(o.TrackerID) }),
		}
		if slices.Contains(fields, rankField) {
			resp["ranks"] = slices.DeleteFunc(rankStints(d, trackers, now), func(s rankStint) bool { return hidden(s.TrackerID) })
		}
		jsonOK(w, resp)
	}
}
