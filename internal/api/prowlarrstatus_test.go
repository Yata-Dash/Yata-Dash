package api

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

// fakeProwlarr answers as Prowlarr does: indexerstatus lists only what is
// blocked now.
type fakeProwlarr struct {
	*httptest.Server
	indexers []map[string]any
	blocked  map[int][2]float64 // indexer: hours since its first error, hours left
	down     bool
	asked    []string
}

const prowlarrKey = "made-up-prowlarr-key"

func (p *fakeProwlarr) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.asked = append(p.asked, strings.TrimPrefix(r.URL.Path, "/api/v1/"))
	if p.down {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	if r.Header.Get("X-Api-Key") != prowlarrKey {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch r.URL.Path {
	case "/api/v1/indexer":
		_ = json.NewEncoder(w).Encode(p.indexers)
	case "/api/v1/indexerstatus":
		at := func(h float64) string {
			return time.Now().Add(time.Duration(h * float64(time.Hour))).UTC().Format(time.RFC3339)
		}
		out := []map[string]any{}
		for id, b := range p.blocked {
			out = append(out, map[string]any{"id": 100 + id, "indexerId": id, "disabledTill": at(b[1]),
				"mostRecentFailure": at(-0.1), "initialFailure": at(-b[0])})
		}
		_ = json.NewEncoder(w).Encode(out)
	default:
		http.NotFound(w, r)
	}
}

func indexer(id int, url string) map[string]any {
	return map[string]any{"id": id, "name": fmt.Sprint("made up ", id), "enable": true, "protocol": "torrent",
		"indexerUrls": []string{url}, "fields": []any{}}
}

// prowlarrDeps has Alpha, whose definition has a second address, and Beta,
// which has none, both in Prowlarr.
func prowlarrDeps(t *testing.T) (*Deps, *fakeProwlarr) {
	t.Helper()
	d := testDeps(t)
	onlyDef(t, d, `{"schema_version":1,"key":"alpha","name":"Alpha","abbr":"AL","url":"https://alpha.example",
		"aliases":["https://alpha-two.example"],"type":"unit3d"}`)
	for _, tr := range []models.Tracker{
		{ID: "a", Name: "Alpha", URL: "https://alpha.example", Type: "unit3d", Enabled: true},
		{ID: "b", Name: "Beta", URL: "https://beta.example", Type: "unit3d", Enabled: true},
	} {
		if err := d.Cfg.AddTracker(tr); err != nil {
			t.Fatal(err)
		}
	}
	p := &fakeProwlarr{blocked: map[int][2]float64{}, indexers: []map[string]any{
		indexer(1, "https://alpha-two.example/"), indexer(2, "https://beta.example/")}}
	p.Server = httptest.NewServer(p)
	t.Cleanup(p.Close)
	setStored(t, d, func(s *models.Settings) { s.ProwlarrURL, s.ProwlarrAPIKey = p.URL, prowlarrKey })
	return d, p
}

// wantFailing reads Prowlarr once and compares the hours a rule sees, -1
// being none.
func wantFailing(t *testing.T, d *Deps, when string, want map[string]float64) {
	t.Helper()
	refreshProwlarr(d)
	for _, tr := range d.Cfg.Trackers() {
		w, ok := want[tr.ID]
		if !ok {
			w = -1
		}
		got := -1.0
		if h := buildTrendContext(d, tr, nil, nil).ProwlarrFailingHours; h != nil {
			got = *h
		}
		if math.Abs(got-w) > 0.05 {
			t.Errorf("%s: %s failing for %.2f hours, want %.2f", when, tr.Name, got, w)
		}
	}
}

func TestProwlarrBlocksFindTheirTracker(t *testing.T) {
	d, p := prowlarrDeps(t)
	wantFailing(t, d, "nothing blocked", nil)
	if fmt.Sprint(p.asked) != "[indexerstatus]" {
		t.Errorf("with nothing blocked it asked for %v, want the one small list", p.asked)
	}
	p.blocked[1] = [2]float64{8, 5}
	wantFailing(t, d, "Alpha, by its second address", map[string]float64{"a": 8})
	p.blocked[2] = [2]float64{2, 1}
	wantFailing(t, d, "and Beta, by its host", map[string]float64{"a": 8, "b": 2})

	p.indexers = append(p.indexers, indexer(3, "https://alpha.example"))
	d.blocks.byID = nil
	wantFailing(t, d, "Alpha works through another indexer", map[string]float64{"b": 2})
	p.blocked[3] = [2]float64{4, 1}
	wantFailing(t, d, "both of Alpha's are blocked: the one tried first", map[string]float64{"a": 4, "b": 2})
	p.indexers[2]["enable"] = false
	wantFailing(t, d, "one of them is switched off in Prowlarr", map[string]float64{"a": 8, "b": 2})
	p.indexers[0]["enable"], p.indexers[1]["protocol"] = false, "usenet"
	d.blocks.byID = nil
	wantFailing(t, d, "switched off, and a usenet one", nil)
}

// Between two blocks an indexer isn't listed, and Prowlarr itself may be
// down: neither is a recovery, or the alert would go out again after each.
func TestProwlarrBlockOutlivesAGap(t *testing.T) {
	d, p := prowlarrDeps(t)
	p.blocked[2] = [2]float64{7, 1}
	wantFailing(t, d, "blocked", map[string]float64{"b": 7})
	delete(p.blocked, 2)
	wantFailing(t, d, "one refresh between two blocks", map[string]float64{"b": 7})
	p.down = true
	wantFailing(t, d, "Prowlarr down", map[string]float64{"b": 7})
	p.down = false
	p.blocked[2] = [2]float64{8, 3}
	wantFailing(t, d, "blocked again", map[string]float64{"b": 8})
	delete(p.blocked, 2)
	wantFailing(t, d, "a gap again", map[string]float64{"b": 8})
	wantFailing(t, d, "two refreshes without", nil)
}

// Prowlarr is asked for a rule that is on, and otherwise left alone.
func TestProwlarrAskedOnlyForARule(t *testing.T) {
	d, p := prowlarrDeps(t)
	p.blocked[2] = [2]float64{7, 1}
	wantFailing(t, d, "the rule every install has", map[string]float64{"b": 7})
	n := d.Cfg.Notifications()
	for i := range n.Rules {
		if n.Rules[i].Conditions[0].Field == "prowlarr_failing_hours" {
			n.Rules[i].Enabled = false
		}
	}
	if err := d.Cfg.UpdateNotifications(n); err != nil {
		t.Fatal(err)
	}
	p.asked = nil
	wantFailing(t, d, "the rule switched off", nil)
	n.Rules = append(n.Rules, models.AlertRule{ID: "mine", Name: "Mine", Enabled: true, Match: "all",
		Conditions: []models.Condition{{Field: "ratio", Op: "lt", Value: "1"}}})
	if err := d.Cfg.UpdateNotifications(n); err != nil {
		t.Fatal(err)
	}
	wantFailing(t, d, "a rule on something else", nil)
	setStored(t, d, func(s *models.Settings) { s.ProwlarrURL, s.ProwlarrAPIKey = "", "" })
	wantFailing(t, d, "not connected", nil)
	if len(p.asked) != 0 {
		t.Errorf("Prowlarr was asked for %v with no rule for it", p.asked)
	}
}
