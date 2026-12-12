package stats

import (
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

// Hit and runs that need looking at now.
//
// Trackers count hit and runs two ways. Some report the ones still open
// (active_hit_and_runs, or a hit_and_runs the def marks as current), and those
// need attention while the count is above zero. Others keep a lifetime record
// that never goes down, so an old, served hit and run would stay flagged
// forever; there the signal is a rise, and it lasts HnRHighlightDays.
const (
	FieldHitAndRuns       = "hit_and_runs"
	FieldActiveHitAndRuns = "active_hit_and_runs"
	// FieldNewHitAndRuns is how far a lifetime count rose within the
	// highlight window. Omitted when it did not rise.
	FieldNewHitAndRuns = "new_hit_and_runs"
	// FieldHnRAttention is true while a tracker's hit and runs need looking
	// at. Only ever true or absent.
	FieldHnRAttention = "hnr_attention"
)

// DefaultHnRHighlightDays is how long a rise stays highlighted when the
// setting is unset.
const DefaultHnRHighlightDays = 7

func (e *Engine) deriveHnRFields(trackerID string, out models.MergedStats, now time.Time) {
	total, hasTotal := out[FieldHitAndRuns]
	open, hasOpen := out[FieldActiveHitAndRuns]
	if !hasOpen && hasTotal && e.AccountPolicy != nil && e.AccountPolicy(trackerID).HitAndRunsAreCurrent {
		open, hasOpen = total, true
	}
	if hasOpen {
		if n, ok := numeric(open.Value); ok && n > 0 {
			out[FieldHnRAttention] = models.StatField{Value: true, Source: open.Source, UpdatedAt: open.UpdatedAt}
		}
		return
	}
	if n, ok := numeric(total.Value); !hasTotal || !ok || n <= 0 || e.DB == nil {
		return
	}
	days := DefaultHnRHighlightDays
	if e.HnRHighlightDays != nil {
		if d := e.HnRHighlightDays(); d > 0 {
			days = d
		}
	}
	rise, err := e.DB.DailyRiseSince(trackerID, FieldHitAndRuns, now.AddDate(0, 0, -days))
	if err != nil || rise <= 0 {
		return
	}
	out[FieldNewHitAndRuns] = models.StatField{Value: rise, Source: total.Source, UpdatedAt: total.UpdatedAt}
	out[FieldHnRAttention] = models.StatField{Value: true, Source: total.Source, UpdatedAt: total.UpdatedAt}
}
