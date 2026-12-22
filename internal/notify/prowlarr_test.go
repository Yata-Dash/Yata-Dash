package notify

import (
	"testing"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

func prowlarrFailing(hours, left float64) TrendContext {
	return TrendContext{ProwlarrFailingHours: &hours,
		ProwlarrRetry: time.Now().Add(time.Duration(left * float64(time.Hour)))}
}

// It fires once when the errors have lasted long enough, says so in words,
// and is quiet while Prowlarr uses the tracker or can't be asked.
func TestProwlarrStoppedUsingATracker(t *testing.T) {
	rec := &fakeRecorder{}
	e := New(staticCfg{models.NotificationConfig{Rules: []models.AlertRule{{ID: "r", Name: "Prowlarr", Enabled: true, Match: "all",
		Conditions: []models.Condition{{Field: FieldProwlarrFailing, Op: "gte", Value: "6"}}}}}}, nil)
	e.SetRecorder(rec)
	tr := models.Tracker{ID: "a", Name: "Alpha", Enabled: true}
	for i, step := range []struct {
		trends TrendContext
		alerts int
	}{
		{TrendContext{}, 0}, {prowlarrFailing(5, 3), 0}, {prowlarrFailing(6.2, 5.1), 1}, {prowlarrFailing(7, 4), 1},
		{TrendContext{}, 1}, {prowlarrFailing(50, 24), 2},
	} {
		e.Evaluate(tr, nil, true, step.trends)
		if len(rec.got) != step.alerts {
			t.Fatalf("step %d: %d alerts, want %d", i, len(rec.got), step.alerts)
		}
	}
	for i, want := range []string{
		"Alpha — Prowlarr has stopped using it, after errors for 6 hours; it tries again in 5 hours",
		"Alpha — Prowlarr has stopped using it, after errors for 2 days; it tries again in 24 hours",
	} {
		if rec.got[i].body != want {
			t.Errorf("alert %d says %q, want %q", i, rec.got[i].body, want)
		}
	}
}

func TestHoursInWords(t *testing.T) {
	for h, want := range map[float64]string{0.2: "less than an hour", 1.2: "1 hour", 47.4: "47 hours", 48: "2 days", 170: "7 days"} {
		if got := fmtHours(h); got != want {
			t.Errorf("%v hours: %q, want %q", h, got, want)
		}
	}
}
