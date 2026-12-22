package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

// TestHostMatches: announce hosts must map to the right tracker site and
// ONLY that tracker — a public tracker's host or a sibling mirror domain
// must never leak a seedsize onto the wrong tracker.
func TestHostMatches(t *testing.T) {
	cases := []struct {
		announce, site string
		want           bool
	}{
		{"oldtoons.world", "oldtoons.world", true},
		{"peer.retroflix.club", "retroflix.club", true},
		{"ramjet.speedapp.io", "speedapp.io", true},
		// Mirror domains with a different registrable name don't match: the
		// def lists them, or qui groups them.
		{"ramjet.speedapp.to", "speedapp.io", false},
		{"ramjet.speedappio.org", "speedapp.io", false},
		// Public/unrelated hosts must never match a configured tracker.
		{"nyaa.tracker.wf", "oldtoons.world", false},
		// Suffix matching is on dot boundaries only.
		{"notoldtoons.world", "oldtoons.world", false},
		{"oldtoons.world.evil.com", "oldtoons.world", false},
	}
	for _, tc := range cases {
		if got := hostMatches(tc.announce, tc.site); got != tc.want {
			t.Errorf("hostMatches(%q, %q) = %v, want %v", tc.announce, tc.site, got, tc.want)
		}
	}
}

// TestTrackerSiteHosts: a tracker configured under one domain must also
// match announce hosts on its def's alias domains — RetroFlix's site is
// retroflix.net but it announces on peer.retroflix.club, and its def lists
// retroflix.club as an alias.
func TestTrackerSiteHosts(t *testing.T) {
	d := testDeps(t)
	hosts := trackerSiteHosts(d, "https://retroflix.net")
	want := map[string]bool{"retroflix.net": false, "retroflix.club": false}
	for _, h := range hosts {
		if _, ok := want[h]; ok {
			want[h] = true
		}
	}
	for h, found := range want {
		if !found {
			t.Errorf("trackerSiteHosts should include %s, got %v", h, hosts)
		}
	}
	// The announce host resolves through the alias.
	matched := false
	for _, h := range hosts {
		if hostMatches("peer.retroflix.club", h) {
			matched = true
		}
	}
	if !matched {
		t.Error("peer.retroflix.club should match via the retroflix.club alias")
	}
	// A tracker with no def still matches on its own URL.
	if hosts := trackerSiteHosts(d, "https://example-no-def.org"); len(hosts) != 1 || hosts[0] != "example-no-def.org" {
		t.Errorf("def-less tracker should keep its own host, got %v", hosts)
	}
}

// TestRefreshQUISeedsizePreservesLayerOnPartialInstanceFailure: with two
// enabled qui instances, one down and one up-but-silent-for-this-tracker,
// the computed total for a tracker is 0 — but that's ambiguous, not
// confirmed-empty, since the down instance might be the one seeding it. The
// previously saved qui layer must survive, not get wiped.
func TestRefreshQUISeedsizePreservesLayerOnPartialInstanceFailure(t *testing.T) {
	d := testDeps(t)

	tr := models.Tracker{ID: "t1", Name: "T1", URL: "https://mytracker.example", Type: "unit3d", Enabled: true}
	if err := d.Cfg.AddTracker(tr); err != nil {
		t.Fatal(err)
	}
	if err := d.Stats.SaveQUI(tr.ID, map[string]any{"seed_size": "50.00 GiB"}); err != nil {
		t.Fatal(err)
	}

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/instances/1/torrents":
			http.Error(w, "instance down", http.StatusInternalServerError)
		case r.URL.Path == "/api/instances/2/torrents":
			fmt.Fprint(w, `{"total":0,"torrents":[]}`)
		default:
			http.Error(w, "unexpected path", http.StatusBadRequest)
		}
	}))
	defer ts.Close()

	settings := d.Cfg.Settings()
	settings.TorrentClients = []models.TorrentClient{quiAt(ts.URL, "", 1, 2)}
	settings.QUISeedsizeMode = "missing"
	if err := d.Cfg.UpdateSettings(settings); err != nil {
		t.Fatal(err)
	}

	refreshQUI(d)

	layer, err := d.DB.Layer(tr.ID, string(models.SourceQUI))
	if err != nil {
		t.Fatal(err)
	}
	if fv, ok := layer["seed_size"]; !ok || fv.Value != "50.00 GiB" {
		t.Errorf("seed_size = %#v, want preserved \"50.00 GiB\" (ambiguous zero from partial instance failure must not clear it)", layer["seed_size"])
	}
}

// seedTorrent is one entry of a made-up qui torrent list.
type seedTorrent struct {
	Hash     string  `json:"hash"`
	Tracker  string  `json:"tracker"`
	Trackers int     `json:"trackers_count"`
	State    string  `json:"state"`
	Progress float64 `json:"progress"`
	Size     int64   `json:"size"`
	Seeded   int64   `json:"seeding_time"`
	Name     string  `json:"name,omitempty"`
	Full     int64   `json:"total_size,omitempty"`
	Got      int64   `json:"downloaded,omitempty"`
	Added    int64   `json:"added_on,omitempty"`
	Health   string  `json:"tracker_health,omitempty"`
	Helper   string  `json:"qui_helper,omitempty"`
}

// torrentQUI serves each instance's torrents a page at a time, as qui does.
type torrentQUI struct {
	*httptest.Server
	mu        sync.Mutex
	instances map[string][]seedTorrent // instance ID → torrents; absent = down
	customs   func(http.ResponseWriter)
	failPage  string // a page that answers 500
	after     func() // runs after each page
	pages     int
}

func newTorrentQUI(t *testing.T) *torrentQUI {
	t.Helper()
	q := &torrentQUI{instances: map[string][]seedTorrent{}, customs: func(w http.ResponseWriter) { fmt.Fprint(w, `[]`) }}
	q.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q.mu.Lock()
		defer q.mu.Unlock()
		if r.URL.Path == "/api/tracker-customizations" {
			q.customs(w)
			return
		}
		id, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/api/instances/"), "/torrents")
		list, up := q.instances[id]
		page := r.URL.Query().Get("page")
		if !ok || !up || page == q.failPage {
			http.Error(w, "down", http.StatusInternalServerError)
			return
		}
		q.pages++
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		n, _ := strconv.Atoi(page)
		from := min(n*limit, len(list))
		_ = json.NewEncoder(w).Encode(map[string]any{
			"total":    len(list),
			"torrents": list[from:min(from+limit, len(list))],
		})
		if q.after != nil {
			q.after()
		}
	}))
	t.Cleanup(q.Close)
	return q
}

// seedDeps: trackers Alpha (t1), Beta (t2) and Gamma (t3), reading seed sizes
// from q's instances.
func seedDeps(t *testing.T, q *torrentQUI, instances ...int) *Deps {
	t.Helper()
	d := testDeps(t)
	for id, name := range map[string]string{"t1": "alpha", "t2": "beta", "t3": "gamma"} {
		tr := models.Tracker{ID: id, Name: name, URL: "https://" + name + ".example", Type: "unit3d", Enabled: true}
		if err := d.Cfg.AddTracker(tr); err != nil {
			t.Fatal(err)
		}
	}
	s := d.Cfg.Settings()
	s.QUISeedsizeMode, s.TorrentClients = "missing", []models.TorrentClient{quiAt(q.URL, "", instances...)}
	if err := d.Cfg.UpdateSettings(s); err != nil {
		t.Fatal(err)
	}
	return d
}

// wantSeedSizes refreshes and compares the stored seed sizes, "" being none.
func wantSeedSizes(t *testing.T, d *Deps, want map[string]string) {
	t.Helper()
	refreshQUI(d)
	for id, w := range want {
		layer, err := d.DB.Layer(id, string(models.SourceQUI))
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		if fv, ok := layer["seed_size"]; ok {
			got = fmt.Sprint(fv.Value)
		}
		if got != w {
			t.Errorf("%s seed_size = %q, want %q", id, got, w)
		}
	}
}

const gib = int64(1) << 30

// Only what a tracker counts is counted: complete, announcing and still
// registered there, once each, over every instance.
func TestQUISeedSizeCountsOnlyWhatIsSeeding(t *testing.T) {
	q := newTorrentQUI(t)
	alpha := "https://tracker.alpha.example/announce/x"
	q.instances["1"] = []seedTorrent{
		{Hash: "a", Tracker: alpha, State: "uploading", Progress: 1, Size: 1 * gib},
		{Hash: "b", Tracker: alpha, State: "stalledUP", Progress: 1, Size: 2 * gib},
		{Hash: "c", Tracker: "https://other.alpha.example/announce", State: "forcedUP", Progress: 1, Size: 4 * gib},
		{Hash: "d", Tracker: alpha, State: "checkingUP", Progress: 1, Size: 8 * gib},
		{Hash: "e", Tracker: alpha, State: "moving", Progress: 1, Size: 16 * gib},
		{Hash: "a", Tracker: alpha, State: "uploading", Progress: 1, Size: 1 * gib}, // moved to the next page meanwhile
		// None of these is being seeded.
		{Hash: "f", Tracker: alpha, State: "moving", Progress: .5, Size: 999 * gib},
		{Hash: "g", Tracker: alpha, State: "pausedUP", Progress: 1, Size: 999 * gib},
		{Hash: "h", Tracker: alpha, State: "stoppedUP", Progress: 1, Size: 999 * gib},
		{Hash: "i", Tracker: alpha, State: "queuedUP", Progress: 1, Size: 999 * gib},
		{Hash: "j", Tracker: alpha, State: "downloading", Progress: .9, Size: 999 * gib},
		{Hash: "k", Tracker: alpha, State: "missingFiles", Progress: 1, Size: 999 * gib},
		{Hash: "l", Tracker: alpha, State: "stalledUP", Progress: 1, Size: 999 * gib, Health: "unregistered"},
		{Hash: "m", Tracker: alpha, State: "stalledUP", Progress: 1, Size: 999 * gib, Helper: "share"},
		// Nor is anything on a tracker that isn't here.
		{Hash: "n", Tracker: "https://elsewhere.example/announce", State: "stalledUP", Progress: 1, Size: 999 * gib},
		{Hash: "o", Tracker: "** [DHT] **", State: "stalledUP", Progress: 1, Size: 999 * gib},
	}
	q.instances["2"] = []seedTorrent{
		{Hash: "a", Tracker: alpha, State: "stalledUP", Progress: 1, Size: 1 * gib},
		{Hash: "p", Tracker: "udp://beta.example:80/announce", State: "stalledUP", Progress: 1, Size: 3 * gib},
	}
	d := seedDeps(t, q, 1, 2)
	if err := d.Stats.SaveQUI("t3", map[string]any{"seed_size": "7.00 GiB"}); err != nil {
		t.Fatal(err)
	}
	wantSeedSizes(t, d, map[string]string{"t1": "32.00 GiB", "t2": "3.00 GiB", "t3": ""})
}

// A long list comes in pages, and one that can't be read leaves the whole
// instance unread rather than short.
func TestQUISeedSizeReadsEveryPage(t *testing.T) {
	q := newTorrentQUI(t)
	for i := range 2*quiPageSize + 5 {
		q.instances["1"] = append(q.instances["1"], seedTorrent{
			Hash: fmt.Sprint(i), Tracker: "https://alpha.example/a", State: "stalledUP", Progress: 1, Size: gib})
	}
	d := seedDeps(t, q, 1)
	wantSeedSizes(t, d, map[string]string{"t1": "1.96 TiB"})
	if q.pages != 3 {
		t.Errorf("read %d pages, want 3", q.pages)
	}
	q.failPage = "2"
	q.instances["1"] = q.instances["1"][:2*quiPageSize+1]
	wantSeedSizes(t, d, map[string]string{"t1": "1.96 TiB"})

	// Removing one that has been read moves the rest up, past the next page.
	q.failPage = ""
	q.after = func() { q.instances["1"] = q.instances["1"][1:] }
	wantSeedSizes(t, d, map[string]string{"t1": "1.96 TiB"})
}

// With one of two instances down, what the other has is not a drop, however
// much there is of it; growth still shows.
func TestQUISeedSizeIsNotLoweredByAnInstanceBeingDown(t *testing.T) {
	q := newTorrentQUI(t)
	seeding := func(size int64) []seedTorrent {
		return []seedTorrent{{Hash: fmt.Sprint(size), Tracker: "https://alpha.example/a", State: "stalledUP", Progress: 1, Size: size}}
	}
	q.instances["1"], q.instances["2"] = seeding(3*gib), seeding(5*gib)
	d := seedDeps(t, q, 1, 2)
	wantSeedSizes(t, d, map[string]string{"t1": "8.00 GiB"})
	delete(q.instances, "2")
	wantSeedSizes(t, d, map[string]string{"t1": "8.00 GiB"})
	q.instances["1"] = seeding(9 * gib)
	wantSeedSizes(t, d, map[string]string{"t1": "9.00 GiB"})
	q.instances["1"], q.instances["2"] = seeding(2*gib), seeding(5*gib)
	wantSeedSizes(t, d, map[string]string{"t1": "7.00 GiB"})
}

// qui's customizations put a tracker's mirror domains together. They can't
// hand it another tracker's torrents, and a key that may not read them, or an
// older qui without them, costs nothing else.
func TestQUISeedSizeFollowsCustomizations(t *testing.T) {
	q := newTorrentQUI(t)
	q.instances["1"] = []seedTorrent{
		{Hash: "a", Tracker: "https://tracker.alpha.example/a", State: "stalledUP", Progress: 1, Size: 1 * gib},
		{Hash: "b", Tracker: "https://alpha-mirror.example/a", State: "stalledUP", Progress: 1, Size: 2 * gib},
		{Hash: "c", Tracker: "https://beta.example/a", State: "stalledUP", Progress: 1, Size: 4 * gib},
	}
	q.customs = func(w http.ResponseWriter) {
		fmt.Fprint(w, `[{"displayName":"Films","domains":["tracker.alpha.example","alpha-mirror.example","beta.example"]}]`)
	}
	d := seedDeps(t, q, 1)
	wantSeedSizes(t, d, map[string]string{"t1": "3.00 GiB", "t2": "6.00 GiB"})

	q.customs = func(w http.ResponseWriter) { http.Error(w, "hiccup", http.StatusInternalServerError) }
	wantSeedSizes(t, d, map[string]string{"t1": "3.00 GiB", "t2": "6.00 GiB"})

	q.customs = func(w http.ResponseWriter) { http.Error(w, "not allowed", http.StatusForbidden) }
	wantSeedSizes(t, d, map[string]string{"t1": "1.00 GiB", "t2": "4.00 GiB"})
}

// Torrents qui can't place for now are not a drop: qBittorrent starting up
// lists them as unchecked, and version 4 names no tracker while none answers.
func TestQUISeedSizeIsNotLoweredByTorrentsItCannotPlace(t *testing.T) {
	q := newTorrentQUI(t)
	d := seedDeps(t, q, 1)
	seeding := func(hash string, size int64) seedTorrent {
		return seedTorrent{Hash: hash, Tracker: "https://alpha.example/a", Trackers: 1, State: "stalledUP", Progress: 1, Size: size}
	}
	q.instances["1"] = []seedTorrent{seeding("a", 3*gib), seeding("b", 5*gib)}
	wantSeedSizes(t, d, map[string]string{"t1": "8.00 GiB"})

	starting, silent := seeding("a", 3*gib), seeding("b", 5*gib)
	starting.State, silent.Tracker = "checkingResumeData", ""
	q.instances["1"] = []seedTorrent{starting, seeding("b", 5*gib)}
	wantSeedSizes(t, d, map[string]string{"t1": "8.00 GiB"})
	q.instances["1"] = []seedTorrent{starting, silent}
	wantSeedSizes(t, d, map[string]string{"t1": "8.00 GiB"})

	// Beyond what they come to, it is one.
	q.instances["1"] = []seedTorrent{starting}
	wantSeedSizes(t, d, map[string]string{"t1": ""})
	// A torrent with no tracker at all will never turn out to be anyone's.
	q.instances["1"] = []seedTorrent{seeding("a", 3*gib), seeding("b", 5*gib)}
	wantSeedSizes(t, d, map[string]string{"t1": "8.00 GiB"})
	silent.Trackers = 0
	q.instances["1"] = []seedTorrent{seeding("a", 3*gib), silent}
	wantSeedSizes(t, d, map[string]string{"t1": "3.00 GiB"})
}

// The average is over everything qui has from a tracker, stopped or not, on
// every instance; it's read only when switched on, and kept while an instance
// is down.
func TestQUISeedTimeEstimate(t *testing.T) {
	q := newTorrentQUI(t)
	alpha := "https://tracker.alpha.example/a"
	q.instances["1"] = []seedTorrent{
		{Hash: "a", Tracker: alpha, State: "stalledUP", Seeded: 100},
		{Hash: "b", Tracker: "https://other.alpha.example/a", State: "stoppedUP", Seeded: 500},
		{Hash: "c", Tracker: alpha, State: "downloading"},
		{Hash: "d", Tracker: alpha, State: "checkingResumeData"},
		{Hash: "e", Tracker: alpha, State: "stalledUP", Seeded: 9999, Helper: "share"},
		{Hash: "f", Tracker: "https://elsewhere.example/a", State: "stalledUP", Seeded: 9999},
		{Hash: "g", Tracker: "https://beta.example/a", State: "downloading"},
	}
	q.instances["2"] = []seedTorrent{{Hash: "h", Tracker: alpha, State: "stalledUP", Seeded: 1000}}
	d := seedDeps(t, q, 1, 2)
	set := func(on bool) {
		t.Helper()
		from := quiConfOf(d.Cfg.Settings())
		s := d.Cfg.Settings()
		s.QUISeedTimeEstimate, s.QUISeedsizeMode = on, "off"
		if err := d.Cfg.UpdateSettings(s); err != nil {
			t.Fatal(err)
		}
		settleQUI(d, from)
	}
	want := func(id, w string) {
		t.Helper()
		layer, err := d.DB.Layer(id, string(models.SourceQUI))
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		if fv, ok := layer["avg_seed_time"]; ok {
			got = fmt.Sprint(fv.Value)
		}
		if got != w {
			t.Errorf("%s avg_seed_time = %q, want %q", id, got, w)
		}
	}
	set(false)
	want("t1", "")
	set(true)
	want("t1", "400")
	want("t2", "")
	delete(q.instances, "2")
	refreshQUI(d)
	want("t1", "400")
	set(false)
	want("t1", "")
}

func TestHostOfURLAndNormalize(t *testing.T) {
	cases := []struct{ in, want string }{
		{"https://oldtoons.world", "oldtoons.world"},
		{"https://www.speedapp.io/", "speedapp.io"},
		{"http://retroflix.club:8080/path", "retroflix.club"},
		{"lst.gg", "lst.gg"}, // schemeless config URL
	}
	for _, tc := range cases {
		if got := normalizeHost(hostOfURL(tc.in)); got != tc.want {
			t.Errorf("normalizeHost(hostOfURL(%q)) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
