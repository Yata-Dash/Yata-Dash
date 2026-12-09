package api

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/defs"
	"github.com/Yata-Dash/Yata-Dash/internal/fetch"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/notify"
)

// heldSite is a tracker whose answers wait until release is called, so a test
// can act while a refresh or scrape is talking to it.
type heldSite struct {
	*httptest.Server
	arrived chan string // "api" or "profile", as each request comes in
	apiBody string      // what the API answers, if not the default
	hits    atomic.Int32
	free    chan struct{}
	once    sync.Once
}

func newHeldSite(t *testing.T) *heldSite {
	t.Helper()
	s := &heldSite{arrived: make(chan string, 8), free: make(chan struct{})}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits.Add(1)
		if strings.HasPrefix(r.URL.Path, "/api/") {
			s.arrived <- "api"
			<-s.free
			if s.apiBody != "" {
				fmt.Fprint(w, s.apiBody)
				return
			}
			fmt.Fprint(w, `{"username":"alice","group":"User","uploaded":400,"downloaded":100,"ratio":4}`)
			return
		}
		s.arrived <- "profile"
		<-s.free
		fmt.Fprint(w, `<html><body><table>
			<tr><td>Uploaded</td><td>1.00 TiB</td></tr>
			<tr><td>Ratio</td><td>2.50</td></tr>
		</table></body></html>`)
	}))
	t.Cleanup(func() { s.release(); s.Close() })
	return s
}

func (s *heldSite) release() { s.once.Do(func() { close(s.free) }) }

func (s *heldSite) await(t *testing.T, want string) {
	t.Helper()
	select {
	case got := <-s.arrived:
		if got != want {
			t.Fatalf("the tracker got a %s request, want %s", got, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("no %s request reached the tracker", want)
	}
}

// removalDeps is a tracker at site's address that can be refreshed and scraped.
func removalDeps(t *testing.T, site *heldSite, id string) (*Deps, models.Tracker) {
	t.Helper()
	d := testDeps(t)
	RefuseRemovedTrackers(d)
	laddered(t, d, site.URL)
	tr := models.Tracker{ID: id, Name: "Ladder", URL: site.URL, Type: "unit3d", APIKey: "k",
		Username: "alice", SessionCookie: "session=abc", Enabled: true}
	if err := d.Cfg.AddTracker(tr); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lastFetchAt.Delete(id) })
	return d, tr
}

func removeTracker(t *testing.T, d *Deps, id string) {
	t.Helper()
	rec := httptest.NewRecorder()
	NewRouter(d).ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/trackers/"+id, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body.String())
	}
	if _, ok := d.Cfg.Tracker(id); ok {
		t.Fatal("the tracker is still configured after its removal")
	}
}

// assertNothingStored fails if any of a tracker's data is in the store.
func assertNothingStored(t *testing.T, d *Deps, id string) {
	t.Helper()
	if layers, err := d.DB.Layers(id); err != nil || len(layers) > 0 {
		t.Errorf("stat layers: %v, %v", layers, err)
	}
	if at, err := d.DB.LatestHistoryAt(id); err != nil || at != 0 {
		t.Errorf("history at %d, %v", at, err)
	}
	if pts, err := d.DB.DailySince(id, time.Unix(0, 0)); err != nil || len(pts) > 0 {
		t.Errorf("daily history: %v, %v", pts, err)
	}
	if last, err := d.DB.LastScrape(id); err != nil || last != 0 {
		t.Errorf("scrape log at %d, %v", last, err)
	}
	if ev, err := d.DB.EventsSince([]string{id}, time.Unix(0, 0)); err != nil || len(ev) > 0 {
		t.Errorf("events: %v, %v", ev, err)
	}
	if days, err := d.DB.ConnectionDaily([]string{id}, time.Unix(0, 0)); err != nil || len(days) > 0 {
		t.Errorf("connection days: %v, %v", days, err)
	}
	if checks, err := d.DB.Checks(); err != nil || len(checks[id]) > 0 {
		t.Errorf("checks: %v, %v", checks[id], err)
	}
	if _, ok := d.DB.LatestGroupLadder(id); ok {
		t.Error("a group ladder is stored")
	}
}

// A tracker removed while a refresh is waiting for its answer stays removed:
// what the answer brings is not stored afterwards.
func TestRemovalDuringRefreshStoresNothing(t *testing.T) {
	site := newHeldSite(t)
	d, tr := removalDeps(t, site, "gone-refresh")
	done := make(chan struct{})
	go func() { defer close(done); refreshTracker(d, tr, true) }()
	site.await(t, "api")

	removeTracker(t, d, tr.ID)
	site.release()
	<-done
	assertNothingStored(t, d, tr.ID)
}

// The same for a scrape waiting for the profile page.
func TestRemovalDuringScrapeStoresNothing(t *testing.T) {
	site := newHeldSite(t)
	d, tr := removalDeps(t, site, "gone-scrape")
	done := make(chan struct{})
	go func() {
		defer close(done)
		NewRouter(d).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/scrape/"+tr.ID, nil))
	}()
	site.await(t, "profile")

	removeTracker(t, d, tr.ID)
	site.release()
	<-done
	assertNothingStored(t, d, tr.ID)
}

// A refresh that was waiting its turn when the tracker was removed doesn't
// contact it at all.
func TestRefreshQueuedBehindRemovalSendsNothing(t *testing.T) {
	site := newHeldSite(t)
	site.release() // nothing to hold: the request should never come
	d, tr := removalDeps(t, site, "gone-queued")
	mu := lockRefresh(tr.ID)
	done := make(chan struct{})
	go func() { defer close(done); refreshTracker(d, tr, true) }()

	removeTracker(t, d, tr.ID)
	mu.Unlock()
	<-done
	if n := site.hits.Load(); n != 0 {
		t.Errorf("the removed tracker got %d requests", n)
	}
	assertNothingStored(t, d, tr.ID)
}

// A Test whose request was still arriving when the tracker was removed
// doesn't contact it.
func TestRemovalWhileATestArrivesSendsNothing(t *testing.T) {
	site := newHeldSite(t)
	site.release()
	d, tr := removalDeps(t, site, "gone-test")
	body, send := io.Pipe()
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		NewRouter(d).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/trackers/"+tr.ID+"/test", body))
	}()
	// Returns once the handler is reading the body.
	if _, err := send.Write([]byte("{")); err != nil {
		t.Fatal(err)
	}

	removeTracker(t, d, tr.ID)
	fmt.Fprint(send, "}")
	send.Close()
	<-done
	if rec.Code != http.StatusNotFound {
		t.Errorf("the Test answered %d %s, want 404", rec.Code, rec.Body.String())
	}
	if n := site.hits.Load(); n != 0 {
		t.Errorf("the removed tracker got %d requests", n)
	}
}

// Type detection stops at the candidate it was trying when the tracker was
// removed.
func TestRemovalDuringDetectStopsIt(t *testing.T) {
	site := newHeldSite(t)
	site.apiBody = `{}` // not stats, so it would go on to the next candidate
	d := testDeps(t)
	RefuseRemovedTrackers(d)
	if err := d.Cfg.AddTracker(models.Tracker{ID: "gone-detect", Name: "No Def", URL: site.URL,
		APIKey: "k", Username: "alice", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		NewRouter(d).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/trackers/gone-detect/detect", nil))
	}()
	site.await(t, "api")

	removeTracker(t, d, "gone-detect")
	site.release()
	<-done
	if rec.Code != http.StatusNotFound {
		t.Errorf("Detect answered %d %s, want 404", rec.Code, rec.Body.String())
	}
	if n := site.hits.Load(); n != 1 {
		t.Errorf("the tracker got %d requests, want only the one under way when it was removed", n)
	}
}

// A refresh that saved a tracker's stats just before it was removed doesn't
// go on to ask for its ranks.
func TestRemovalBeforeTheGroupLadderSendsNothing(t *testing.T) {
	site := newHeldSite(t)
	site.apiBody = `{"auto":[{"id":1,"title":"User","requirements":[]}]}`
	site.release()
	d := testDeps(t)
	RefuseRemovedTrackers(d)
	dir := t.TempDir()
	for name, body := range map[string]string{
		"types/ranked.json": `{"schema_version":1,"key":"ranked","label":"Ranked","api":{"kind":"custom"},
			"custom_api":{"path":"/api/user","auth_method":"api_key_header","field_map":{"username":"username"}},
			"group_api":{"path":"/api/groups","ladder":"auto"}}`,
		"trackers/ranked.json": fmt.Sprintf(`{"schema_version":1,"key":"ranked","name":"Ranked",
			"abbr":"RNK","url":%q,"type":"ranked"}`, site.URL),
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	reg, err := defs.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	d.Reg, d.Fetch = reg, fetch.NewClient(reg, "")
	tr := models.Tracker{ID: "gone-ladder", Name: "Ranked", URL: site.URL, Type: "ranked", APIKey: "k", Enabled: true}
	if err := d.Cfg.AddTracker(tr); err != nil {
		t.Fatal(err)
	}

	// A rank the stored ranks don't have is always asked about.
	maybeRefreshGroupLadder(d, tr, "Unheard of")
	if n := site.hits.Load(); n != 1 {
		t.Fatalf("%d requests for the ranks of a tracker that is there, want 1", n)
	}
	removeTracker(t, d, tr.ID)
	maybeRefreshGroupLadder(d, tr, "Unheard of")
	if n := site.hits.Load(); n != 1 {
		t.Errorf("the removed tracker got %d requests", n-1)
	}
}

// heldRecorder holds a refresh in its alert step until free is closed.
type heldRecorder struct{ in, free chan struct{} }

func (r heldRecorder) RecordAlert(_, _, _, _, _, _ string) {
	r.in <- struct{}{}
	<-r.free
}

// A removal waits for a refresh that is deciding alerts for the tracker, so no
// alert is decided after the tracker is gone.
func TestRemovalWaitsForARefreshDecidingAlerts(t *testing.T) {
	site := newHeldSite(t)
	site.apiBody = `{"username":"alice","group":"Power User","uploaded":400,"downloaded":100,"ratio":4}`
	site.release()
	d, tr := removalDeps(t, site, "alerting")
	if err := d.Cfg.UpdateNotifications(models.NotificationConfig{Rules: []models.AlertRule{{
		ID: "r1", Name: "Promotions", Enabled: true, Match: "any",
		Conditions: []models.Condition{{Field: "promoted", Op: "is_true"}},
	}}}); err != nil {
		t.Fatal(err)
	}
	rec := heldRecorder{in: make(chan struct{}, 1), free: make(chan struct{})}
	d.Alerts = notify.New(d.Cfg, nil)
	d.Alerts.SetRecorder(rec)
	// The group the last refresh saw, so this one is a promotion.
	if err := d.Stats.SaveAPI(tr.ID, map[string]any{"group": "User"}); err != nil {
		t.Fatal(err)
	}

	refreshed := make(chan struct{})
	go func() { defer close(refreshed); refreshTracker(d, tr, true) }()
	select {
	case <-rec.in:
	case <-time.After(10 * time.Second):
		t.Fatal("the promotion raised no alert")
	}
	deleted := make(chan int, 1)
	go func() {
		w := httptest.NewRecorder()
		NewRouter(d).ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/trackers/"+tr.ID, nil))
		deleted <- w.Code
	}()
	select {
	case code := <-deleted:
		close(rec.free)
		<-refreshed
		t.Fatalf("the removal (%d) went ahead while the refresh was deciding an alert", code)
	case <-time.After(150 * time.Millisecond):
	}
	close(rec.free)
	<-refreshed
	select {
	case code := <-deleted:
		if code != http.StatusOK {
			t.Fatalf("delete = %d", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the removal never finished")
	}
	assertNothingStored(t, d, tr.ID)
}

// removingRecorder removes a tracker during the first alert raised: it waits
// until the removal is done or is waiting its turn.
type removingRecorder struct {
	d      *Deps
	remove string
	got    []string // the trackers alerts were raised for
	done   chan int // the removal's status
}

func (r *removingRecorder) RecordAlert(_, _, trackerID, _, _, _ string) {
	r.got = append(r.got, trackerID)
	if len(r.got) > 1 {
		return
	}
	go func() {
		w := httptest.NewRecorder()
		NewRouter(r.d).ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/trackers/"+r.remove, nil))
		r.done <- w.Code
	}()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if len(r.done) > 0 {
			return
		}
		if !removals.TryRLock() {
			return
		}
		removals.RUnlock()
	}
}

// Saving a new alert rule checks it against every tracker. One removed while
// it does raises no alert, though its stats were read before it went.
func TestRemovalDuringRuleSaveRaisesNoAlert(t *testing.T) {
	const rule = `{"id":"low","name":"Low ratio","enabled":true,"match":"all",
		"conditions":[{"field":"ratio","op":"lt","value":"1"}]}`
	for method, body := range map[string]string{
		http.MethodPatch: `{"upsert_rules":[` + rule + `]}`,
		http.MethodPut:   `{"destinations":[],"rules":[` + rule + `]}`,
	} {
		t.Run(method, func(t *testing.T) {
			d := testDeps(t)
			RefuseRemovedTrackers(d)
			for _, id := range []string{"first", "second"} {
				if err := d.Cfg.AddTracker(models.Tracker{ID: id, Name: id, Type: models.TypeManual, Enabled: true}); err != nil {
					t.Fatal(err)
				}
				if err := d.Stats.SaveManual(id, map[string]any{"ratio": "0.5"}); err != nil {
					t.Fatal(err)
				}
			}
			rec := &removingRecorder{d: d, remove: "second", done: make(chan int, 1)}
			d.Alerts = notify.New(d.Cfg, nil)
			d.Alerts.SetRecorder(rec)

			w := httptest.NewRecorder()
			NewRouter(d).ServeHTTP(w, httptest.NewRequest(method, "/api/notifications", strings.NewReader(body)))
			if w.Code != http.StatusOK {
				t.Fatalf("save = %d %s", w.Code, w.Body.String())
			}
			select {
			case code := <-rec.done:
				if code != http.StatusOK {
					t.Fatalf("delete = %d", code)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the removal never finished")
			}
			if len(rec.got) != 1 || rec.got[0] != "first" {
				t.Errorf("alerts raised for %v, want only first: second was removed", rec.got)
			}
		})
	}
}
