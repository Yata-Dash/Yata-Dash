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
		fmt.Fprint(w, `{"counts":{"status":{"unregistered":1,"tracker_down":0,"tracker_error":0,"errored":0},
			"trackerTransfers":{"mytracker.example":{"totalSize":1099511627776}}}}`)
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
