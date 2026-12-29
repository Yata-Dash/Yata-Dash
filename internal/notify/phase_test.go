package notify

import (
	"testing"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

// liveCfg is a config the test changes between passes.
type liveCfg struct{ staticCfg }

// lowRatio is an engine with one rule, primed with the ratio above its line,
// and a function that evaluates one ratio and returns how many alerts there
// have been so far.
func lowRatio(t *testing.T, cooldown int) (e *Engine, cfg *liveCfg, at func(ratio string) int) {
	t.Helper()
	cfg = &liveCfg{staticCfg{models.NotificationConfig{Rules: []models.AlertRule{{
		ID: "r1", Name: "Low ratio", Enabled: true, Match: "all", CooldownMins: cooldown,
		Conditions: []models.Condition{{Field: "ratio", Op: "lt", Value: "1.0"}}}}}}}
	rec := &fakeRecorder{}
	e = New(cfg, nil)
	e.SetRecorder(rec)
	at = func(ratio string) int {
		e.Evaluate(models.Tracker{ID: "t1", Name: "T"}, merged(map[string]any{"ratio": ratio}), true, TrendContext{})
		return len(rec.got)
	}
	if n := at("2.0"); n != 0 {
		t.Fatalf("%d alerts while the ratio is fine", n)
	}
	return e, cfg, at
}

// What comes back within the cooldown is said once that is over, if it is
// still true then, and only once.
func TestCooldownHoldsAnAlertBack(t *testing.T) {
	e, _, at := lowRatio(t, 60)
	if n := at("0.5"); n != 1 {
		t.Fatalf("first drop: %d alerts, want 1", n)
	}
	at("2.0")
	if n := at("0.5"); n != 1 || e.phases["t1"]["r1"] != ruleWaiting {
		t.Fatalf("second drop within the cooldown: %d alerts, phase %v; want 1, waiting", n, e.phases["t1"]["r1"])
	}
	over := func() { e.lastFired["r1|t1"] = time.Now().Add(-2 * time.Hour) }
	over()
	if n := at("0.5"); n != 2 {
		t.Errorf("cooldown over and still low: %d alerts, want 2", n)
	}
	over()
	if n := at("0.5"); n != 2 {
		t.Errorf("already said: %d alerts, want still 2", n)
	}
}

func TestCooldownDropsWhatIsOverByThen(t *testing.T) {
	e, _, at := lowRatio(t, 60)
	for _, ratio := range []string{"0.5", "2.0", "0.5", "2.0"} {
		at(ratio)
	}
	e.lastFired["r1|t1"] = time.Now().Add(-2 * time.Hour)
	if n := at("2.0"); n != 1 {
		t.Errorf("%d alerts, want 1: it recovered before the cooldown ended", n)
	}
}

// A rule that is off, gone or no longer covers the tracker forgets where it
// stood, so the next occurrence after it is back is not taken for the old one.
func TestInactiveRuleStartsAfresh(t *testing.T) {
	for name, change := range map[string]func(*models.NotificationConfig){
		"off":          func(n *models.NotificationConfig) { n.Rules[0].Enabled = false },
		"out of scope": func(n *models.NotificationConfig) { n.Rules[0].TrackerIDs = []string{"other"} },
		"removed":      func(n *models.NotificationConfig) { n.Rules = nil },
	} {
		t.Run(name, func(t *testing.T) {
			_, cfg, at := lowRatio(t, 0)
			if n := at("0.5"); n != 1 {
				t.Fatalf("first drop: %d alerts, want 1", n)
			}
			was := cfg.cfg
			cfg.cfg.Rules = append([]models.AlertRule{}, was.Rules...)
			change(&cfg.cfg)
			at("2.0")
			cfg.cfg = was
			if n := at("0.5"); n != 2 {
				t.Errorf("dropped again after the rule came back: %d alerts, want 2", n)
			}
		})
	}
}

// A pin that can't be measured for a while keeps what was last known of it.
func TestPinRemembersThroughAnUnknownPass(t *testing.T) {
	rec := &fakeRecorder{}
	e := New(staticCfg{models.NotificationConfig{Rules: []models.AlertRule{{ID: "r1", Enabled: true,
		Conditions: []models.Condition{{Field: "pathway_ready", Op: "is_true"}}}}}}, nil)
	e.SetRecorder(rec)
	pass := func(row PinRow) int {
		row.Key = "A → B"
		e.EvaluatePins(models.Tracker{ID: "a"}, nil, []PinRow{row}, TrendContext{})
		return len(rec.got)
	}
	pass(PinRow{Unknown: true}) // never measured: nothing to remember
	if n := pass(PinRow{TrackerID: "a", Ready: true}); n != 0 {
		t.Fatalf("first measured ready: %d alerts, want none", n)
	}
	pass(PinRow{TrackerID: "a"})
	pass(PinRow{Unknown: true})
	if n := pass(PinRow{TrackerID: "a", Ready: true}); n != 1 {
		t.Errorf("ready after a pass that couldn't tell: %d alerts, want 1", n)
	}
}
