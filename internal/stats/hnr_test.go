package stats

import (
	"testing"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

// A lifetime count is highlighted for a set number of days after it rises,
// then not again until it next rises.
func TestHnRRiseIsHighlightedForTheSetDays(t *testing.T) {
	e := newEngine(t)
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	day := func(n int) time.Time { return now.AddDate(0, 0, -n) }
	record := func(at time.Time, v float64) {
		if err := e.DB.RecordDaily("t1", at, map[string]float64{"hit_and_runs": v}); err != nil {
			t.Fatal(err)
		}
	}
	record(day(20), 2)
	record(day(10), 2)
	record(day(5), 3) // a new one five days ago
	record(day(1), 3)

	derive := func(days int) models.MergedStats {
		e.HnRHighlightDays = func() int { return days }
		out := models.MergedStats{"hit_and_runs": {Value: 3.0, Source: models.SourceAPI}}
		e.deriveHnRFields("t1", out, now)
		return out
	}
	out := derive(7)
	if out[FieldHnRAttention].Value != true || out[FieldNewHitAndRuns].Value != 1.0 {
		t.Errorf("rise five days ago, seven-day highlight: %v", out)
	}
	if out := derive(3); len(out) != 1 {
		t.Errorf("rise five days ago, three-day highlight: %v", out)
	}
	// Unset means the default week.
	e.HnRHighlightDays = nil
	out = models.MergedStats{"hit_and_runs": {Value: 3.0}}
	e.deriveHnRFields("t1", out, now)
	if out[FieldHnRAttention].Value != true {
		t.Errorf("unset setting: %v", out)
	}
}

// The first value Yata sees is not a rise: a tracker added today has not just
// gained its whole count. Nor is a count of zero worth highlighting.
func TestHnRFirstValueAndZeroAreNotHighlighted(t *testing.T) {
	e := newEngine(t)
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	if err := e.DB.RecordDaily("t1", now, map[string]float64{"hit_and_runs": 4}); err != nil {
		t.Fatal(err)
	}
	out := models.MergedStats{"hit_and_runs": {Value: 4.0}}
	e.deriveHnRFields("t1", out, now)
	if len(out) != 1 {
		t.Errorf("first value: %v", out)
	}
	if err := e.DB.RecordDaily("t1", now.AddDate(0, 0, -3), map[string]float64{"hit_and_runs": 0}); err != nil {
		t.Fatal(err)
	}
	out = models.MergedStats{"hit_and_runs": {Value: 0.0}}
	e.deriveHnRFields("t1", out, now)
	if len(out) != 1 {
		t.Errorf("zero now: %v", out)
	}
}

// Where a tracker reports open hit and runs, they decide: highlighted while
// any are open, however old, and never for a lifetime count alone.
func TestHnROpenOnesDecide(t *testing.T) {
	e := newEngine(t)
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	for i, v := range []float64{1, 5} {
		if err := e.DB.RecordDaily("t1", now.AddDate(0, 0, i-1), map[string]float64{"hit_and_runs": v}); err != nil {
			t.Fatal(err)
		}
	}
	out := models.MergedStats{"hit_and_runs": {Value: 5.0}, "active_hit_and_runs": {Value: 0.0}}
	e.deriveHnRFields("t1", out, now)
	if _, ok := out[FieldHnRAttention]; ok {
		t.Errorf("none open, lifetime count rose: %v", out)
	}
	out = models.MergedStats{"hit_and_runs": {Value: 5.0}, "active_hit_and_runs": {Value: 1.0}}
	e.deriveHnRFields("t1", out, now)
	if out[FieldHnRAttention].Value != true {
		t.Errorf("one open: %v", out)
	}

	// A def can say its hit_and_runs counts only open ones.
	e.AccountPolicy = func(string) AccountPolicy { return AccountPolicy{HitAndRunsAreCurrent: true} }
	out = models.MergedStats{"hit_and_runs": {Value: 2.0}}
	e.deriveHnRFields("t2", out, now)
	if out[FieldHnRAttention].Value != true {
		t.Errorf("current count of two: %v", out)
	}
	out = models.MergedStats{"hit_and_runs": {Value: 0.0}}
	e.deriveHnRFields("t1", out, now)
	if _, ok := out[FieldHnRAttention]; ok {
		t.Errorf("current count of zero, though it fell: %v", out)
	}
}

// A count that went down and back up rose; falls never count against a rise.
func TestDailyRiseIgnoresFalls(t *testing.T) {
	e := newEngine(t)
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	for i, v := range []float64{3, 1, 2, 4} {
		if err := e.DB.RecordDaily("t1", now.AddDate(0, 0, i-3), map[string]float64{"hit_and_runs": v}); err != nil {
			t.Fatal(err)
		}
	}
	rise, err := e.DB.DailyRiseSince("t1", "hit_and_runs", now.AddDate(0, 0, -2))
	if err != nil || rise != 3 {
		t.Errorf("rise = %v, %v; want 3 (1 → 2 → 4 from a baseline of 3 → 1)", rise, err)
	}
}
