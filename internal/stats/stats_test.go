package stats

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/store"
)

// TestMergedQUISeedsizeModes: where the qui layer's seed_size lands for each
// QUISeedsizeMode — and that qui NEVER beats the tracker's own API.
func TestMergedQUISeedsizeModes(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "q.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	e := New(db)
	mode := "off"
	e.QUISeedMode = func() string { return mode }

	// Three layers disagree about seed_size; API also has a field qui lacks.
	_ = e.SaveAPI("t1", map[string]any{"uploaded": "5.00 TiB"})
	_ = e.SaveScrape("t1", map[string]any{"seed_size": "2.00 TiB"})
	_ = e.SaveQUI("t1", map[string]any{"seed_size": "9.00 TiB"})

	seedFrom := func(wantVal string, wantSrc models.Source) {
		t.Helper()
		m, err := e.Merged("t1")
		if err != nil {
			t.Fatal(err)
		}
		f := m["seed_size"]
		if f.Value != wantVal || f.Source != wantSrc {
			t.Errorf("mode %s: seed_size = %v from %s, want %v from %s",
				mode, f.Value, f.Source, wantVal, wantSrc)
		}
	}

	seedFrom("2.00 TiB", models.SourceScrape) // off: qui layer invisible
	mode = "missing"
	seedFrom("2.00 TiB", models.SourceScrape) // scrape has it → qui only fills gaps
	mode = "prefer"
	seedFrom("9.00 TiB", models.SourceQUI) // beats the scrape

	// Scrape loses the stat (returns zero) → "missing" now fills from qui.
	_ = e.SaveScrape("t1", map[string]any{"seed_size": "0 B"})
	mode = "missing"
	seedFrom("9.00 TiB", models.SourceQUI)

	// The tracker's API starts reporting seed_size → it wins in EVERY mode.
	_ = e.SaveAPI("t1", map[string]any{"uploaded": "5.00 TiB", "seed_size": "3.00 TiB"})
	for _, m := range []string{"off", "missing", "prefer"} {
		mode = m
		seedFrom("3.00 TiB", models.SourceAPI)
	}

	// Clearing the qui layer removes the stat when nothing else has it.
	_ = e.SaveAPI("t1", map[string]any{"uploaded": "5.00 TiB"})
	_ = e.SaveQUI("t1", map[string]any{})
	mode = "prefer"
	m, _ := e.Merged("t1")
	if f, ok := m["seed_size"]; ok && meaningful(f.Value) {
		t.Errorf("cleared qui layer + zero scrape should leave no seed_size, got %+v", f)
	}
}

// qui's average seed time is an estimate: used only when switched on, whatever
// the seed size mode, and only where nothing else has the stat.
func TestMergedQUISeedTimeEstimate(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "q.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	e := New(db)
	on, mode := false, "off"
	e.QUISeedTime = func() bool { return on }
	e.QUISeedMode = func() string { return mode }
	_ = e.SaveQUI("t1", map[string]any{"avg_seed_time": 9e6})

	want := func(what string, src models.Source) {
		t.Helper()
		m, err := e.Merged("t1")
		if err != nil {
			t.Fatal(err)
		}
		if got := m["avg_seed_time"].Source; got != src {
			t.Errorf("%s: avg_seed_time came from %q, want %q", what, got, src)
		}
		if got := m.Estimated("avg_seed_time"); got != (src == models.SourceQUI) {
			t.Errorf("%s: estimated = %v", what, got)
		}
	}
	for _, mode = range []string{"off", "missing", "prefer"} {
		on = false
		want("off, seed size "+mode, "")
		on = true
		want("on, seed size "+mode, models.SourceQUI)
	}
	_ = e.SaveManual("t1", map[string]any{"avg_seed_time": "20D"})
	want("typed in", models.SourceManual)
	_ = e.SaveScrape("t1", map[string]any{"avg_seed_time": "30D"})
	want("scraped", models.SourceScrape)
	_ = e.SaveAPI("t1", map[string]any{"avg_seed_time": 4e6})
	want("from the API", models.SourceAPI)
}

func TestGrowthRatesFromDailyRollups(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "r.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	e := New(db)

	// 8 daily rollups, uploaded growing 10 GiB/day (1000 → 1070).
	now := time.Now().UTC()
	for i := 7; i >= 0; i-- {
		at := now.AddDate(0, 0, -i)
		_ = db.RecordDaily("t1", at, map[string]float64{
			"uploaded":     1000 + float64(7-i)*10,
			"bonus_points": 50000 + float64(7-i)*500,
			"seed_size":    2000, // flat → no rate
		})
	}
	r := e.GrowthRates("t1")
	if r["uploaded"] < 9.5 || r["uploaded"] > 10.5 {
		t.Errorf("uploaded rate = %v, want ~10 GiB/day", r["uploaded"])
	}
	if r["bonus_points"] < 490 || r["bonus_points"] > 510 {
		t.Errorf("bonus rate = %v, want ~500/day", r["bonus_points"])
	}
	if _, ok := r["seed_size"]; ok {
		t.Errorf("flat seed_size should be omitted, got %v", r["seed_size"])
	}
}

func TestGrowthRatesFallsBackToFineHistory(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "r2.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	e := New(db)

	// Only fine history (no daily rollups yet — a fresh tracker), 6h span.
	now := time.Now().UTC()
	_ = db.AddHistory("t1", now.Add(-6*time.Hour), map[string]float64{"uploaded": 100})
	_ = db.AddHistory("t1", now, map[string]float64{"uploaded": 105}) // +5 GiB in 6h = 20/day

	r := e.GrowthRates("t1")
	if r["uploaded"] < 18 || r["uploaded"] > 22 {
		t.Errorf("fine-history fallback rate = %v, want ~20 GiB/day", r["uploaded"])
	}
}

func TestDeclineSignalsRatioDeclining(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "d1.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	e := New(db)

	// 8 daily rollups, ratio declining from 1.40 to 1.05 (~0.05/day).
	now := time.Now().UTC()
	for i := 7; i >= 0; i-- {
		at := now.AddDate(0, 0, -i)
		_ = db.RecordDaily("t1", at, map[string]float64{"ratio": 1.40 - float64(7-i)*0.05})
	}
	sig := e.DeclineSignals("t1")
	if sig.RatioPerDay == nil {
		t.Fatal("expected a ratio rate")
	}
	if *sig.RatioPerDay > -0.03 || *sig.RatioPerDay < -0.07 {
		t.Errorf("ratio rate = %v, want ~-0.05/day", *sig.RatioPerDay)
	}
}

// TestDeclineSignalsRatioFlatIsNil: a ratio that isn't moving (under the
// noise floor) yields no signal — same "flat stat can't be projected" rule
// GrowthRates applies to its one-directional fields.
func TestDeclineSignalsRatioFlatIsNil(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "d2.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	e := New(db)

	now := time.Now().UTC()
	for i := 7; i >= 0; i-- {
		_ = db.RecordDaily("t1", now.AddDate(0, 0, -i), map[string]float64{"ratio": 1.20})
	}
	if sig := e.DeclineSignals("t1"); sig.RatioPerDay != nil {
		t.Errorf("flat ratio should yield no signal, got %v", *sig.RatioPerDay)
	}
}

// TestDeclineSignalsDropPct covers the seed_size/seeding drop-% math: a real
// decline over the week reports a positive percentage; a flat-to-zero
// baseline and a too-short span both stay nil; and growth (the stat going
// UP) is nil too — a drop is never negative.
func TestDeclineSignalsDropPct(t *testing.T) {
	now := time.Now().UTC()

	t.Run("decline reports a positive drop", func(t *testing.T) {
		db, err := store.Open(filepath.Join(t.TempDir(), "drop1.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		e := New(db)
		// seed_size 100 → 75 over the week (25% drop).
		for i := 7; i >= 0; i-- {
			v := 100.0 - float64(7-i)*(25.0/7)
			_ = db.RecordDaily("t1", now.AddDate(0, 0, -i), map[string]float64{"seed_size": v})
		}
		sig := e.DeclineSignals("t1")
		if sig.SeedSizeDrop7dPct == nil {
			t.Fatal("expected a seed_size drop signal")
		}
		if *sig.SeedSizeDrop7dPct < 20 || *sig.SeedSizeDrop7dPct > 30 {
			t.Errorf("seed_size drop = %v, want ~25%%", *sig.SeedSizeDrop7dPct)
		}
	})

	t.Run("zero baseline is nil", func(t *testing.T) {
		db, err := store.Open(filepath.Join(t.TempDir(), "drop2.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		e := New(db)
		for i := 7; i >= 0; i-- {
			v := 0.0
			if i < 4 {
				v = 10.0 // some seeding shows up partway through, from a zero baseline
			}
			_ = db.RecordDaily("t1", now.AddDate(0, 0, -i), map[string]float64{"seeding": v})
		}
		if sig := e.DeclineSignals("t1"); sig.SeedingDrop7dPct != nil {
			t.Errorf("zero baseline should yield no drop signal, got %v", *sig.SeedingDrop7dPct)
		}
	})

	t.Run("span under 24h is nil", func(t *testing.T) {
		db, err := store.Open(filepath.Join(t.TempDir(), "drop3.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		e := New(db)
		// Only fine history, 6h apart — well under the drop%'s 24h floor even
		// though it clears GrowthRates' 3h fine-history floor.
		_ = db.AddHistory("t1", now.Add(-6*time.Hour), map[string]float64{"seed_size": 100})
		_ = db.AddHistory("t1", now, map[string]float64{"seed_size": 50})
		if sig := e.DeclineSignals("t1"); sig.SeedSizeDrop7dPct != nil {
			t.Errorf("sub-24h span should yield no drop signal, got %v", *sig.SeedSizeDrop7dPct)
		}
	})

	t.Run("growth is nil, never a negative percentage", func(t *testing.T) {
		db, err := store.Open(filepath.Join(t.TempDir(), "drop4.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		e := New(db)
		for i := 7; i >= 0; i-- {
			v := 100.0 + float64(7-i)*5 // growing, not dropping
			_ = db.RecordDaily("t1", now.AddDate(0, 0, -i), map[string]float64{"seed_size": v})
		}
		if sig := e.DeclineSignals("t1"); sig.SeedSizeDrop7dPct != nil {
			t.Errorf("growth should yield no drop signal, got %v", *sig.SeedSizeDrop7dPct)
		}
	})
}

// TestRatesAcrossMidnightUseRealElapsedTime: rates use real sample times, not
// midnight labels, so 23:00 → 00:30 counts as 1.5h, not a day.
func TestRatesAcrossMidnightUseRealElapsedTime(t *testing.T) {
	midnight := time.Now().UTC().Truncate(24 * time.Hour)
	// record mirrors Engine.Record: one fine sample plus the daily upsert.
	record := func(t *testing.T, db *store.DB, at time.Time, fields map[string]float64) {
		t.Helper()
		if err := db.AddHistory("t1", at, fields); err != nil {
			t.Fatal(err)
		}
		if err := db.RecordDaily("t1", at, fields); err != nil {
			t.Fatal(err)
		}
	}
	open := func(t *testing.T) (*store.DB, *Engine) {
		t.Helper()
		db, err := store.Open(filepath.Join(t.TempDir(), "mid.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return db, New(db)
	}

	t.Run("1.5h straddling midnight is too short to project", func(t *testing.T) {
		db, e := open(t)
		record(t, db, midnight.Add(-time.Hour), map[string]float64{"uploaded": 1000})
		record(t, db, midnight.Add(30*time.Minute), map[string]float64{"uploaded": 1006.25})
		// 1.5h is under both the daily and fine-history floors.
		if r, ok := e.GrowthRates("t1")["uploaded"]; ok {
			t.Errorf("uploaded rate = %v over 1.5h of history, want none", r)
		}
	})

	t.Run("real rate once the fine floor is cleared", func(t *testing.T) {
		db, e := open(t)
		record(t, db, midnight.Add(-time.Hour), map[string]float64{"uploaded": 1000})
		record(t, db, midnight.Add(30*time.Minute), map[string]float64{"uploaded": 1006.25})
		record(t, db, midnight.Add(2*time.Hour), map[string]float64{"uploaded": 1012.5})
		// 12.5 GiB in 3h = 100 GiB/day.
		if r := e.GrowthRates("t1")["uploaded"]; r < 99.9 || r > 100.1 {
			t.Errorf("uploaded rate = %v, want 100 GiB/day", r)
		}
	})

	t.Run("a 1.5h dip is not a multi-day drop", func(t *testing.T) {
		db, e := open(t)
		record(t, db, midnight.Add(-time.Hour), map[string]float64{"seed_size": 100})
		record(t, db, midnight.Add(30*time.Minute), map[string]float64{"seed_size": 50})
		if sig := e.DeclineSignals("t1"); sig.SeedSizeDrop7dPct != nil {
			t.Errorf("seed_size drop = %v over 1.5h, want none (24h span required)", *sig.SeedSizeDrop7dPct)
		}
	})
}

func TestRateFromPointsGuards(t *testing.T) {
	// Too-short span → no rate.
	pts := []store.HistoryPoint{
		{RecordedAt: 0, Value: 100},
		{RecordedAt: 3600, Value: 200}, // 1h span
	}
	if _, ok := rateFromPoints(pts, 3*3600); ok {
		t.Error("span under threshold should yield no rate")
	}
	// Declining stat → no rate.
	decl := []store.HistoryPoint{
		{RecordedAt: 0, Value: 200},
		{RecordedAt: 86400, Value: 100},
	}
	if _, ok := rateFromPoints(decl, 3600); ok {
		t.Error("declining stat should yield no rate")
	}
}

// TestNumericSnapshotSkipsNonFinite: a downloaded=0 tracker reports ratio as
// the string "Infinity" (strconv.ParseFloat("Infinity") = +Inf). That field
// must be dropped — an unrecorded ratio, not a poisoned history row — while
// every other numeric field still records normally.
func TestNumericSnapshotSeedTimes(t *testing.T) {
	got := NumericSnapshot(models.MergedStats{"avg_seed_time": {Value: "10D"}, "total_seedtime": {Value: 86400.0}})
	if got["avg_seed_time"] != 864000 || got["total_seedtime"] != 86400 {
		t.Errorf("seed times recorded as %v, want seconds", got)
	}
}

func TestNumericSnapshotSkipsNonFinite(t *testing.T) {
	merged := models.MergedStats{
		"ratio":    {Value: "Infinity", Source: models.SourceAPI},
		"uploaded": {Value: "10.00 GiB", Source: models.SourceAPI},
	}
	fields := NumericSnapshot(merged)
	if _, ok := fields["ratio"]; ok {
		t.Errorf("infinite ratio should be omitted, got %v", fields["ratio"])
	}
	if fields["uploaded"] != 10 {
		t.Errorf("uploaded = %v, want 10", fields["uploaded"])
	}
}

// writeLayerAt writes a layer with an explicit timestamp — SaveAPI/SaveScrape
// always stamp "now", and staleness is the whole point here.
func writeLayerAt(t *testing.T, db *store.DB, id string, src models.Source, at time.Time, fields map[string]any) {
	t.Helper()
	if err := db.ReplaceLayer(id, string(src), fields, at); err != nil {
		t.Fatal(err)
	}
}

// TestMergedDemotesStaleAPI: when a tracker's API stops answering while its
// profile scrape keeps working, the merge must stop serving the API's frozen
// values. This is the Unwalled case — a week of "current" stats that were a
// week old, presented with no hint that they were.
func TestMergedDemotesStaleAPI(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "stale.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	e := New(db)
	now := time.Now()

	ratioFrom := func(id, wantVal string, wantSrc models.Source, what string) {
		t.Helper()
		m, err := e.Merged(id)
		if err != nil {
			t.Fatal(err)
		}
		f, ok := m["ratio"]
		if !ok {
			t.Fatalf("%s: ratio missing", what)
		}
		if f.Value != wantVal || f.Source != wantSrc {
			t.Errorf("%s: ratio = %v from %s, want %v from %s", what, f.Value, f.Source, wantVal, wantSrc)
		}
	}

	// API a week old, scrape four minutes old → the scrape wins, and says so.
	writeLayerAt(t, db, "dead", models.SourceAPI, now.AddDate(0, 0, -7), map[string]any{"ratio": "2.10"})
	writeLayerAt(t, db, "dead", models.SourceScrape, now.Add(-4*time.Minute), map[string]any{"ratio": "2.44"})
	ratioFrom("dead", "2.44", models.SourceScrape, "API stale a week")

	// Just inside the grace period → nothing moves. A night of timeouts must
	// not reshuffle where a tracker's numbers come from.
	writeLayerAt(t, db, "blip", models.SourceAPI, now.Add(-2*24*time.Hour), map[string]any{"ratio": "3.00"})
	writeLayerAt(t, db, "blip", models.SourceScrape, now.Add(-time.Minute), map[string]any{"ratio": "3.50"})
	ratioFrom("blip", "3.00", models.SourceAPI, "API 2 days old (inside grace)")

	// Stale API but an even older scrape → swapping would trade old for older,
	// so the API keeps the field.
	writeLayerAt(t, db, "both", models.SourceAPI, now.AddDate(0, 0, -7), map[string]any{"ratio": "4.00"})
	writeLayerAt(t, db, "both", models.SourceScrape, now.AddDate(0, 0, -20), map[string]any{"ratio": "4.90"})
	ratioFrom("both", "4.00", models.SourceAPI, "scrape older than the stale API")

	// No scrape at all (API-only tracker) → the API's values stand however old
	// they are; there is nothing better to show.
	writeLayerAt(t, db, "apionly", models.SourceAPI, now.AddDate(0, 0, -30), map[string]any{"ratio": "5.00"})
	ratioFrom("apionly", "5.00", models.SourceAPI, "API-only tracker")

	// A successful fetch ends it immediately — no hysteresis to unwind.
	writeLayerAt(t, db, "dead", models.SourceAPI, now, map[string]any{"ratio": "2.90"})
	ratioFrom("dead", "2.90", models.SourceAPI, "API recovered")
}

// TestMergedStaleAPIKeepsManualLast: demoting the API must not disturb the
// rest of the order — manual is a fallback for what nothing else reports, and
// must never outrank a real source just because the API went quiet.
func TestMergedStaleAPIKeepsManualLast(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "stale2.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	e := New(db)
	now := time.Now()

	writeLayerAt(t, db, "t1", models.SourceAPI, now.AddDate(0, 0, -9), map[string]any{"ratio": "1.10"})
	writeLayerAt(t, db, "t1", models.SourceScrape, now.Add(-time.Hour), map[string]any{"ratio": "1.55"})
	writeLayerAt(t, db, "t1", models.SourceManual, now, map[string]any{"ratio": "9.99", "join_date": "2020-01-01"})

	m, err := e.Merged("t1")
	if err != nil {
		t.Fatal(err)
	}
	if m["ratio"].Value != "1.55" || m["ratio"].Source != models.SourceScrape {
		t.Errorf("ratio = %v from %s, want 1.55 from scrape (manual must not win)", m["ratio"].Value, m["ratio"].Source)
	}
	if m["join_date"].Value != "2020-01-01" || m["join_date"].Source != models.SourceManual {
		t.Errorf("join_date = %v from %s, want the manual value", m["join_date"].Value, m["join_date"].Source)
	}
}

// TestAPIZeroIsAnAnswer: a zero the tracker's API actually reported must reach
// the UI as 0, not as "—".
//
// The merge used to drop "0", "0 B" and "0.00 B" from every layer alike, which
// is right for a scraped page (a stat it doesn't render looks identical to a
// genuine nought) but wrong for an API that said so plainly. Trackers reporting
// no approved uploads, or nothing seeding, showed those stats as unknown — Yata
// looking broken over a number it had been given.
func TestAPIZeroIsAnAnswer(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "z.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	e := New(db)

	if err := e.SaveAPI("t1", map[string]any{
		"uploads_approved": "0",      // count as a string
		"seed_size":        "0 B",    // size formatted from a zero byte count
		"buffer":           "0.00 B", // the other zero-size spelling
		"seeding":          0,        // numeric zero
		"ratio":            "2.58",
	}); err != nil {
		t.Fatal(err)
	}
	m, err := e.Merged("t1")
	if err != nil {
		t.Fatal(err)
	}
	for field, want := range map[string]any{
		"uploads_approved": "0",
		"seed_size":        "0 B",
		"buffer":           "0.00 B",
		"seeding":          float64(0),
		"ratio":            "2.58",
	} {
		got, ok := m[field]
		if !ok {
			t.Errorf("%s was dropped — an API zero is an answer", field)
			continue
		}
		if got.Value != want {
			t.Errorf("%s = %#v, want %#v", field, got.Value, want)
		}
		if got.Source != models.SourceAPI {
			t.Errorf("%s source = %s, want api", field, got.Source)
		}
	}
}

// TestScrapeCorrectsAZeroishAPIValue: accepting API zeros must not cost the
// scrape its ability to correct one. Some APIs answer 0 for a field they never
// populate, and a profile page that reads a real number is better evidence —
// so a zero is shown when nothing else has the field, and overridden when
// something does.
func TestScrapeCorrectsAZeroishAPIValue(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "z3.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	e := New(db)

	// fl_tokens: API says 0, the profile page says 6 → the page wins.
	// invites:   API says 0 and nothing else has it → 0 is the answer.
	_ = e.SaveAPI("t1", map[string]any{"fl_tokens": "0", "invites": "0"})
	_ = e.SaveScrape("t1", map[string]any{"fl_tokens": "6"})

	m, err := e.Merged("t1")
	if err != nil {
		t.Fatal(err)
	}
	if got := m["fl_tokens"]; got.Value != "6" || got.Source != models.SourceScrape {
		t.Errorf("fl_tokens = %v from %s, want the scrape's 6", got.Value, got.Source)
	}
	if got := m["invites"]; got.Value != "0" || got.Source != models.SourceAPI {
		t.Errorf("invites = %v from %s, want the API's 0 to stand", got.Value, got.Source)
	}
}

// TestScrapedZeroStillYields: the other half of the same rule. A profile page
// renders a stat it hasn't got exactly like a real zero, so a scraped zero must
// keep standing aside for a lower layer that does know the value.
func TestScrapedZeroStillYields(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "z2.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	e := New(db)

	_ = e.SaveScrape("t1", map[string]any{"seed_size": "0 B"})
	_ = e.SaveManual("t1", map[string]any{"seed_size": "4.00 TiB"})

	m, err := e.Merged("t1")
	if err != nil {
		t.Fatal(err)
	}
	if got := m["seed_size"]; got.Value != "4.00 TiB" || got.Source != models.SourceManual {
		t.Errorf("seed_size = %v from %s, want the manual value to fill the scrape's zero",
			got.Value, got.Source)
	}
}

// A scraped size of nothing is no answer, however it is written, so it never
// hides a number another source still has.
func TestScrapedZeroBytesIsNoAnswer(t *testing.T) {
	for v, want := range map[string]bool{
		"0 B": false, "0B": false, "0.00B": false, "0.00 b": false, "0": false,
		"12B": true, "0.01 B": true, "0 GiB": true, "10B": true,
	} {
		if got := meaningful(v); got != want {
			t.Errorf("meaningful(%q) = %v, want %v", v, got, want)
		}
	}
	db, err := store.Open(filepath.Join(t.TempDir(), "zero.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now()
	writeLayerAt(t, db, "z", models.SourceAPI, now.AddDate(0, 0, -7), map[string]any{"downloaded": "5 GiB"})
	writeLayerAt(t, db, "z", models.SourceScrape, now.Add(-time.Minute), map[string]any{"downloaded": "0B"})
	m, err := New(db).Merged("z")
	if err != nil {
		t.Fatal(err)
	}
	if got := m["downloaded"]; got.Value != "5 GiB" || got.Source != models.SourceAPI {
		t.Errorf("downloaded = %v from %s, want 5 GiB from the API", got.Value, got.Source)
	}
}
