package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

// heldQUI is a qui with one instance whose first unfiltered torrents request
// waits for release, so a test can change settings while a pass is in flight.
type heldQUI struct {
	*httptest.Server
	arrived chan struct{}
	release chan struct{}
	once    sync.Once
}

// newHeldQUI reports 1 TiB seeded and one unregistered torrent on
// mytracker.example.
func newHeldQUI(t *testing.T) *heldQUI {
	t.Helper()
	q := &heldQUI{arrived: make(chan struct{}), release: make(chan struct{})}
	q.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/instances/1/torrents" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("filters") != "" {
			fmt.Fprint(w, `{"total":1,"torrents":[{"tracker":"https://mytracker.example/announce/abc"}]}`)
			return
		}
		first := false
		q.once.Do(func() { first = true })
		if first {
			close(q.arrived)
			<-q.release
		}
		fmt.Fprint(w, `{"counts":{"status":{"unregistered":1,"tracker_down":0,"tracker_error":0,"errored":0}},"total":1,
			"torrents":[{"hash":"a","tracker":"https://mytracker.example/announce","state":"stalledUP","progress":1,"size":1099511627776}]}`)
	}))
	t.Cleanup(func() {
		q.once.Do(func() {})
		select {
		case <-q.release:
		default:
			close(q.release)
		}
		q.Close()
	})
	return q
}

// settleFixture: a tracker qui knows as mytracker.example, settings pointed
// at url, and the pass the test holds already in flight.
func settleFixture(t *testing.T, seedMode string, alerts bool, stored map[string]any) (*Deps, http.Handler, *heldQUI, chan struct{}) {
	t.Helper()
	d := testDeps(t)
	tr := models.Tracker{ID: "t1", Name: "T1", URL: "https://mytracker.example", Type: "unit3d", Enabled: true}
	if err := d.Cfg.AddTracker(tr); err != nil {
		t.Fatal(err)
	}
	if stored != nil {
		if err := d.Stats.SaveQUI(tr.ID, stored); err != nil {
			t.Fatal(err)
		}
	}
	q := newHeldQUI(t)
	s := d.Cfg.Settings()
	s.QUIURL, s.QUIAPIKey, s.QUISeedsizeMode, s.QUIAlertsEnabled = q.URL, "k1", seedMode, alerts
	s.QUIEnabledInstances = []int{1}
	if err := d.Cfg.UpdateSettings(s); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		refreshQUI(d)
	}()
	select {
	case <-q.arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("the pass never asked qui")
	}
	return d, NewRouter(d), q, done
}

// finish lets the held pass go and waits for it and for the settle pass the
// settings change started.
func finish(t *testing.T, q *heldQUI, done chan struct{}) {
	t.Helper()
	// A clear that doesn't wait for the pass in flight has finished by now.
	time.Sleep(50 * time.Millisecond)
	close(q.release)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the pass never finished")
	}
	quiWork.Wait()
}

func quiLayer(t *testing.T, d *Deps) map[string]any {
	t.Helper()
	layers, err := d.Stats.DB.Layers("t1")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]any{}
	for k, fv := range layers[string(models.SourceQUI)] {
		out[k] = fv.Value
	}
	return out
}

// Problem counts switched off while a pass was reading qui: the pass must not
// write them back after they were cleared, or rules keep matching them.
func TestQUIPassDoesNotWriteCountsSwitchedOffWhileItRan(t *testing.T) {
	d, router, q, done := settleFixture(t, "off", true, map[string]any{"qui_unregistered": 5})
	if rec := patchSettingsRaw(t, router, http.MethodPatch, `{"qui_alerts_enabled":false}`); rec.Code != http.StatusOK {
		t.Fatalf("patch: %d %s", rec.Code, rec.Body.String())
	}
	finish(t, q, done)
	for k := range quiLayer(t, d) {
		if strings.HasPrefix(k, "qui_") {
			t.Errorf("%s stored after problem counts were switched off", k)
		}
	}
}

// qui moved to another address while a pass was reading the old one, and the
// new one doesn't answer: nothing from the old address may be written.
func TestQUIPassForAnOldAddressWritesNothing(t *testing.T) {
	d, router, q, done := settleFixture(t, "missing", false, nil)
	down := quiFixture(t, true)
	defer down.Close()
	body := fmt.Sprintf(`{"qui_url":%q,"qui_api_key":"k2"}`, down.URL)
	if rec := patchSettingsRaw(t, router, http.MethodPatch, body); rec.Code != http.StatusOK {
		t.Fatalf("patch: %d %s", rec.Code, rec.Body.String())
	}
	finish(t, q, done)
	if v, ok := quiLayer(t, d)["seed_size"]; ok {
		t.Errorf("seed_size %v from the old qui address was stored", v)
	}
}

// Removing qui removes what it reported: with no qui to ask, its seed size
// and problem counts would otherwise stay merged indefinitely.
func TestRemovingQUIClearsWhatItReported(t *testing.T) {
	d, router, q, done := settleFixture(t, "missing", true, nil)
	finish(t, q, done) // the first pass completes and writes
	if got := quiLayer(t, d); got["seed_size"] == nil || got["qui_unregistered"] == nil {
		t.Fatalf("the first pass wrote %v", got)
	}
	if rec := patchSettingsRaw(t, router, http.MethodPatch, `{"qui_url":""}`); rec.Code != http.StatusOK {
		t.Fatalf("patch: %d %s", rec.Code, rec.Body.String())
	}
	quiWork.Wait()
	if got := quiLayer(t, d); len(got) != 0 {
		t.Errorf("qui layer after removing qui: %v", got)
	}
}

// A pass that got past its settings check just before qui moved writes the old
// address's numbers. The settle pass after the move must not keep them when
// the new address doesn't answer.
func TestQUIPassFinishingAsTheAddressChangesLeavesNothing(t *testing.T) {
	d := testDeps(t)
	if err := d.Cfg.AddTracker(models.Tracker{ID: "t1", Name: "T1", URL: "https://mytracker.example", Type: "unit3d", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	// The pass's first write waits here: after its settings check, before
	// the store has the layer.
	atWrite, resume := make(chan struct{}), make(chan struct{})
	var once sync.Once
	d.DB.TrackerExists = func(string) bool {
		once.Do(func() { close(atWrite); <-resume })
		return true
	}
	live := newHeldQUI(t)
	close(live.release) // answers at once
	s := d.Cfg.Settings()
	s.QUIURL, s.QUIAPIKey, s.QUISeedsizeMode, s.QUIEnabledInstances = live.URL, "k1", "missing", []int{1}
	if err := d.Cfg.UpdateSettings(s); err != nil {
		t.Fatal(err)
	}
	router := NewRouter(d)
	done := make(chan struct{})
	go func() {
		defer close(done)
		refreshQUI(d)
	}()
	select {
	case <-atWrite:
	case <-time.After(5 * time.Second):
		t.Fatal("the pass never wrote")
	}
	down := quiFixture(t, true)
	defer down.Close()
	body := fmt.Sprintf(`{"qui_url":%q,"qui_api_key":"k2"}`, down.URL)
	if rec := patchSettingsRaw(t, router, http.MethodPatch, body); rec.Code != http.StatusOK {
		t.Fatalf("patch: %d %s", rec.Code, rec.Body.String())
	}
	close(resume)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the pass never finished")
	}
	quiWork.Wait()
	if v, ok := quiLayer(t, d)["seed_size"]; ok {
		t.Errorf("seed_size %v from the old qui address was kept", v)
	}
}

// What qui reported stays through an outage at the same address, but not
// through a move: the new address's answer replaces it, or nothing does.
func TestQUIAddressChangeDropsWhatTheOldAddressReported(t *testing.T) {
	d := testDeps(t)
	for _, tr := range []models.Tracker{
		{ID: "t1", Name: "T1", URL: "https://mytracker.example", Type: "unit3d", Enabled: true},
		{ID: "t2", Name: "T2", URL: "https://other.example", Type: "unit3d", Enabled: false},
		{ID: "t3", Name: "T3", URL: "https://third.example", Type: "unit3d", Enabled: true},
	} {
		if err := d.Cfg.AddTracker(tr); err != nil {
			t.Fatal(err)
		}
	}
	storeOld := func() {
		t.Helper()
		if err := d.Stats.SaveQUI("t1", map[string]any{"seed_size": "5 GiB", "qui_unregistered": 5}); err != nil {
			t.Fatal(err)
		}
		if err := d.Stats.SaveQUI("t2", map[string]any{"seed_size": "2 TiB"}); err != nil {
			t.Fatal(err)
		}
	}
	layerOf := func(id string) map[string]any {
		t.Helper()
		layers, err := d.Stats.DB.Layers(id)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]any{}
		for k, fv := range layers[string(models.SourceQUI)] {
			out[k] = fv.Value
		}
		return out
	}
	patch := func(router http.Handler, body string) {
		t.Helper()
		if rec := patchSettingsRaw(t, router, http.MethodPatch, body); rec.Code != http.StatusOK {
			t.Fatalf("patch %s: %d %s", body, rec.Code, rec.Body.String())
		}
		quiWork.Wait()
	}
	downA, downB := quiFixture(t, true), quiFixture(t, true)
	defer downA.Close()
	defer downB.Close()
	s := d.Cfg.Settings()
	s.QUIURL, s.QUIAPIKey, s.QUISeedsizeMode, s.QUIAlertsEnabled, s.QUIEnabledInstances = downA.URL, "k1", "missing", true, []int{1}
	if err := d.Cfg.UpdateSettings(s); err != nil {
		t.Fatal(err)
	}
	router := NewRouter(d)
	storeOld()

	// Same address, qui down, a setting changed: everything stays.
	patch(router, `{"qui_seedsize_mode":"prefer"}`)
	if got := layerOf("t1"); got["seed_size"] == nil || got["qui_unregistered"] == nil {
		t.Errorf("an outage at the same address lost t1's qui values: %v", got)
	}
	if got := layerOf("t2"); got["seed_size"] == nil {
		t.Errorf("an outage at the same address lost t2's seed size: %v", got)
	}

	// Moved to an address that doesn't answer: nothing of the old one stays.
	patch(router, fmt.Sprintf(`{"qui_url":%q,"qui_api_key":"k2"}`, downB.URL))
	for _, id := range []string{"t1", "t2"} {
		if got := layerOf(id); len(got) != 0 {
			t.Errorf("%s kept the old qui address's values after a move to one that's down: %v", id, got)
		}
	}

	// Moved to one that answers: its numbers replace the old ones, and a
	// tracker the pass skips (disabled) keeps none of the old address's.
	storeOld()
	live := newHeldQUI(t)
	close(live.release)
	patch(router, fmt.Sprintf(`{"qui_url":%q,"qui_api_key":"k3"}`, live.URL))
	if got := layerOf("t1"); got["seed_size"] == nil || got["seed_size"] == "5 GiB" {
		t.Errorf("t1 after a move to a qui that answers: %v", got)
	}
	if got := layerOf("t2"); len(got) != 0 {
		t.Errorf("disabled t2 kept the old qui address's values: %v", got)
	}

	// An instance added that doesn't answer: a partial answer carries a
	// tracker's values over when they came from this qui, not from before
	// the change.
	if err := d.Stats.SaveQUI("t3", map[string]any{"seed_size": "3 GiB", "qui_unregistered": 2}); err != nil {
		t.Fatal(err)
	}
	patch(router, `{"qui_enabled_instances":[1,2]}`)
	if got := layerOf("t3"); len(got) != 0 {
		t.Errorf("t3 kept values from before the instances changed: %v", got)
	}
}
