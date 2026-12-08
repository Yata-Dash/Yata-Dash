package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

// heldSite is a tracker whose answers wait until release is called, so a test
// can act while a refresh or scrape is talking to it.
type heldSite struct {
	*httptest.Server
	arrived chan string // "api" or "profile", as each request comes in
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
