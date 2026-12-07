package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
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
		// Mirror domains with a different registrable name don't match —
		// they duplicate a host that does, and per-instance MAX absorbs it.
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
			fmt.Fprint(w, `{"counts":{"trackerTransfers":{}}}`)
		default:
			http.Error(w, "unexpected path", http.StatusBadRequest)
		}
	}))
	defer ts.Close()

	settings := d.Cfg.Settings()
	settings.QUIURL = ts.URL
	settings.QUISeedsizeMode = "missing"
	settings.QUIEnabledInstances = []int{1, 2}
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

// TestRefreshQUISeedsizeFromTrackerGroups: qui v1.37 dropped the per-host
// totals from the torrents response; they come from tracker-groups instead,
// named by customization display name or by domain. Older instances still
// answer the old way, and the two shapes add up across instances. The
// customizations list is fetched once per refresh, not once per instance.
func TestRefreshQUISeedsizeFromTrackerGroups(t *testing.T) {
	d := testDeps(t)
	const gib = int64(1) << 30
	for _, tr := range []models.Tracker{
		{ID: "t1", Name: "Alpha", URL: "https://alpha.example", Type: "unit3d", Enabled: true},
		{ID: "t2", Name: "Beta", URL: "https://beta.example", Type: "unit3d", Enabled: true},
		{ID: "t3", Name: "Gamma", URL: "https://gamma.example", Type: "unit3d", Enabled: true},
	} {
		if err := d.Cfg.AddTracker(tr); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Stats.SaveQUI("t3", map[string]any{"seed_size": "7.00 GiB"}); err != nil {
		t.Fatal(err)
	}

	customsCalls := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/instances/1/torrents", "/api/instances/3/torrents":
			fmt.Fprint(w, `{"counts":{"status":{},"trackers":{"tracker.alpha.example":3}}}`)
		case "/api/instances/2/torrents":
			fmt.Fprintf(w, `{"counts":{"trackerTransfers":{"tracker.alpha.example":{"totalSize":%d}}}}`, gib)
		case "/api/instances/1/tracker-groups":
			fmt.Fprintf(w, `{"groups":[{"group":"Alpha","torrents":3,"size":%d},{"group":"beta.example","torrents":2,"size":%d},{"group":"Public","torrents":1,"size":99}]}`, 2*gib, 3*gib)
		case "/api/instances/3/tracker-groups":
			fmt.Fprint(w, `{"groups":[]}`)
		case "/api/tracker-customizations":
			customsCalls++
			fmt.Fprint(w, `[{"id":1,"displayName":"Alpha","domains":["tracker.alpha.example"]}]`)
		default:
			http.Error(w, "unexpected path", http.StatusBadRequest)
		}
	}))
	defer ts.Close()

	settings := d.Cfg.Settings()
	settings.QUIURL = ts.URL
	settings.QUISeedsizeMode = "prefer"
	settings.QUIEnabledInstances = []int{1, 2, 3}
	if err := d.Cfg.UpdateSettings(settings); err != nil {
		t.Fatal(err)
	}

	refreshQUI(d)

	want := map[string]string{"t1": "3.00 GiB", "t2": "3.00 GiB", "t3": ""}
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
	if customsCalls != 1 {
		t.Errorf("tracker customizations fetched %d times, want once per refresh", customsCalls)
	}
}

// TestRefreshQUISeedsizeKeepsLayerWhenGroupsUnreadable: an instance that
// answers the torrents call but not tracker-groups has unknown seed sizes,
// which must not clear what the layer already holds.
func TestRefreshQUISeedsizeKeepsLayerWhenGroupsUnreadable(t *testing.T) {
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
		if r.URL.Path == "/api/instances/1/torrents" {
			fmt.Fprint(w, `{"counts":{"status":{}}}`)
			return
		}
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer ts.Close()

	settings := d.Cfg.Settings()
	settings.QUIURL = ts.URL
	settings.QUISeedsizeMode = "missing"
	settings.QUIEnabledInstances = []int{1}
	if err := d.Cfg.UpdateSettings(settings); err != nil {
		t.Fatal(err)
	}

	refreshQUI(d)

	layer, err := d.DB.Layer(tr.ID, string(models.SourceQUI))
	if err != nil {
		t.Fatal(err)
	}
	if fv, ok := layer["seed_size"]; !ok || fv.Value != "50.00 GiB" {
		t.Errorf("seed_size = %#v, want preserved \"50.00 GiB\"", layer["seed_size"])
	}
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
