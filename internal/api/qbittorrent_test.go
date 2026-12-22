package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/qbittorrent/qbittest"
)

// ── The pass ────────────────────────────────────────────────────────────────

// directDeps reads qb directly: trackers Alpha (t1, five days' seeding asked
// for), Beta (t2) and Gamma (t3), every count on, and no qui.
func directDeps(t *testing.T, qb *qbittest.Server) *Deps {
	t.Helper()
	d := needDeps(t, newTorrentQUI(t))
	setStored(t, d, func(s *models.Settings) {
		def := models.DefaultSettings()
		s.QUIURL, s.QUIEnabledInstances = def.QUIURL, def.QUIEnabledInstances // as they are for someone without qui
		s.QBittorrentURL, s.QBittorrentUsername, s.QBittorrentPassword = qb.URL, qb.User, qb.Pass
		s.QUISeedTimeEstimate = true
	})
	return d
}

// seeded is a torrent on a tracker, downloaded and seeded for ten days. msg is
// what its tracker says is wrong, "" being nothing.
func seeded(hash, tracker, state, msg string) qbittest.Torrent {
	url, status := "https://tracker."+tracker+".example/announce/x", 2
	if msg != "" {
		status = 4
	}
	return qbittest.Torrent{"hash": hash, "name": "made up " + hash, "tracker": url, "trackers_count": 1, "state": state,
		"progress": 1, "size": gib, "total_size": gib, "downloaded": gib, "ratio": 1, "seeding_time": 10 * daySeconds,
		"added_on": 1_700_000_000,
		"trackers": []any{map[string]any{"url": url, "status": status, "msg": msg}}}
}

func but(t qbittest.Torrent, key string, value any) qbittest.Torrent {
	t[key] = value
	return t
}

// wantLayer refreshes and compares everything the torrent clients say of a
// tracker.
func wantLayer(t *testing.T, d *Deps, id string, want map[string]string) {
	t.Helper()
	refreshQUI(d)
	layer, err := d.DB.Layer(id, string(models.SourceQUI))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for k, fv := range layer {
		got[k] = fmt.Sprint(fv.Value)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\ngot  %v\nwant %v", id, got, want)
	}
}

func counts(unregistered, down, refused, errored int, more ...string) map[string]string {
	out := map[string]string{"qui_unregistered": fmt.Sprint(unregistered), "qui_tracker_down": fmt.Sprint(down),
		"qui_tracker_error": fmt.Sprint(refused), "qui_errored": fmt.Sprint(errored)}
	for i := 0; i < len(more); i += 2 {
		out[more[i]] = more[i+1]
	}
	return out
}

func manyTorrents() []qbittest.Torrent {
	return []qbittest.Torrent{
		seeded("a", "alpha", "uploading", ""),
		seeded("b", "alpha", "stalledUP", ""),
		but(seeded("c", "alpha", "stalledUP", ""), "seeding_time", daySeconds), // four days short
		but(seeded("d", "alpha", "stoppedUP", ""), "seeding_time", daySeconds),
		seeded("e", "alpha", "stalledUP", "Unregistered torrent"),
		seeded("f", "alpha", "stalledUP", "timed out"),
		seeded("g", "alpha", "missingFiles", ""),
		seeded("h", "beta", "stalledUP", "Your account is not enabled!"),
		seeded("i", "nobody-knows", "stalledUP", "Unregistered torrent"),
		// A magnet link still looking for its files.
		{"hash": "j", "tracker": "https://tracker.alpha.example/announce/x", "trackers_count": 1, "state": "metaDL", "size": -1, "total_size": -1},
	}
}

func TestQBittorrentGivesWhatQUIDoes(t *testing.T) {
	qb := qbittest.New(t)
	qb.Torrents = manyTorrents()
	d := directDeps(t, qb)
	// Five on Alpha seeded for ten days, two for one and one not at all: the
	// average has them all in.
	average := (5*10 + 2) * daySeconds / 8
	wantLayer(t, d, "t1", counts(1, 1, 0, 1, "seed_size", "4.00 GiB", "avg_seed_time", fmt.Sprint(average),
		"qui_seed_needed", "2", "qui_seed_stopped", "1"))
	wantLayer(t, d, "t2", counts(0, 0, 1, 0, "seed_size", "1.00 GiB", "avg_seed_time", fmt.Sprint(10*daySeconds)))
	wantLayer(t, d, "t3", counts(0, 0, 0, 0))
	if n := qb.Logins(); n != 1 {
		t.Errorf("%d logins for three passes, want 1", n)
	}
}

// Before 5.1 it can't say what trackers answer. That is unknown, not zero: a
// rule on unregistered torrents must stay quiet, not read as all clear.
func TestQBittorrentThatCannotListTrackers(t *testing.T) {
	qb := qbittest.New(t)
	qb.Version = "v4.6.7"
	qb.Torrents = manyTorrents()[4:7]
	d := directDeps(t, qb)
	wantLayer(t, d, "t1", map[string]string{"qui_errored": "1", "seed_size": "2.00 GiB",
		"avg_seed_time": fmt.Sprint(10 * daySeconds), "qui_seed_needed": "0", "qui_seed_stopped": "0"})
	if bar := directBar(t, d); bar["unregistered"] != nil {
		t.Errorf("bar: unregistered = %v, want nothing", bar["unregistered"])
	}
}

// What it said last stands while it is off.
func TestQBittorrentSwitchedOff(t *testing.T) {
	qb := qbittest.New(t)
	qb.Torrents = manyTorrents()[:5]
	d := directDeps(t, qb)
	want := counts(1, 0, 0, 0, "seed_size", "3.00 GiB", "avg_seed_time", fmt.Sprint((3*10+2)*daySeconds/5),
		"qui_seed_needed", "2", "qui_seed_stopped", "1")
	wantLayer(t, d, "t1", want)
	qb.Close()
	wantLayer(t, d, "t1", want)
}

// qui's own torrents and those of another qBittorrent add up.
func TestQBittorrentBesideQUI(t *testing.T) {
	q, qb := newTorrentQUI(t), qbittest.New(t)
	q.instances["1"] = []seedTorrent{{Hash: "a", Added: 1_600_000_000, Tracker: "https://tracker.alpha.example/announce", State: "uploading", Progress: 1, Size: 4 * gib}}
	qb.Torrents = manyTorrents()[:5] // "a" too, added at another time: the same torrent, in two clients
	d := directDeps(t, qb)
	setStored(t, d, func(s *models.Settings) { s.QUIURL, s.QUIEnabledInstances = q.URL, []int{1} })
	wantSeedSizes(t, d, map[string]string{"t1": "7.00 GiB"})
	if n := storedCount(t, d, "qui_unregistered"); n != "1" {
		t.Errorf("unregistered = %s, want 1", n)
	}

	// Either one being down leaves what they add up to unknown, so it stands.
	delete(q.instances, "1")
	wantSeedSizes(t, d, map[string]string{"t1": "7.00 GiB"})
}

// Connected both through qui and directly, one client's torrents count once.
func TestQBittorrentThatQUIManagesCountsOnce(t *testing.T) {
	q, qb := newTorrentQUI(t), qbittest.New(t)
	qb.Torrents = manyTorrents()[:5]
	for _, tor := range qb.Torrents {
		st := seedTorrent{Hash: tor["hash"].(string), Added: 1_700_000_000, Tracker: tor["tracker"].(string), State: tor["state"].(string), Progress: 1, Size: gib}
		if st.Hash == "e" {
			st.Health = "unregistered"
		}
		q.instances["1"] = append(q.instances["1"], st)
	}
	d := directDeps(t, qb)
	setStored(t, d, func(s *models.Settings) { s.QUIURL, s.QUIEnabledInstances = q.URL, []int{1} })
	wantSeedSizes(t, d, map[string]string{"t1": "3.00 GiB"})
	// One added and one removed between the two reads changes nothing.
	qb.Set(func(s *qbittest.Server) {
		s.Torrents = append(s.Torrents[1:], but(seeded("new", "alpha", "uploading", ""), "added_on", 1_800_000_000))
	})
	wantSeedSizes(t, d, map[string]string{"t1": "3.00 GiB"})
	// qui's own count of unregistered torrents (none, in this fake) is the one
	// that stands.
	if n := storedCount(t, d, "qui_unregistered"); n != "0" {
		t.Errorf("unregistered = %s, want qui's 0", n)
	}
}

// While qui's torrents can't be read there is no telling whether it manages the
// same client, so the counts of the two aren't added up.
func TestQBittorrentBesideAnUnreadQUI(t *testing.T) {
	q, qb := newTorrentQUI(t), qbittest.New(t)
	qb.Torrents = manyTorrents()[4:5] // unregistered
	q.instances["1"] = []seedTorrent{{Hash: "e", Added: 1_700_000_000, Tracker: "https://tracker.alpha.example/announce", State: "uploading", Progress: 1, Size: gib}}
	for i := range quiPageSize {
		q.instances["1"] = append(q.instances["1"], seedTorrent{Hash: fmt.Sprint("more", i), Tracker: "https://tracker.beta.example/announce", State: "uploading", Progress: 1})
	}
	d := directDeps(t, qb)
	setStored(t, d, func(s *models.Settings) { s.QUIURL, s.QUIEnabledInstances = q.URL, []int{1} })
	for _, failPage := range []string{"", "1"} {
		q.failPage = failPage
		refreshQUI(d)
		if n := storedCount(t, d, "qui_unregistered"); n != "0" {
			t.Errorf("page %q failing: unregistered = %s, want qui's 0", failPage, n)
		}
	}
}

func TestSameClient(t *testing.T) {
	at := func(added int64, hashes string) (list []quiTorrent) {
		for _, h := range hashes {
			list = append(list, quiTorrent{Hash: string(h), AddedOn: added})
		}
		return list
	}
	for _, tc := range []struct {
		name string
		a, b []quiTorrent
		want bool
	}{
		{"the same", at(1, "abc"), at(1, "abc"), true},
		{"some added or removed in between", at(1, "abcd"), at(1, "bcdefg"), true},
		{"the same torrents, added at other times", at(1, "abc"), at(2, "abc"), false},
		{"a few moved over with their times", at(1, "abcde"), at(1, "abxyz"), false},
		{"nothing in one", at(1, "abc"), nil, false},
		{"nothing in either", nil, nil, false},
	} {
		if got := sameClient(tc.a, tc.b); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func storedCount(t *testing.T, d *Deps, field string) string {
	t.Helper()
	layer, err := d.DB.Layer("t1", string(models.SourceQUI))
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprint(layer[field].Value)
}

// An address is filled in for qui from the start. Where qBittorrent is read
// directly, that alone doesn't make a qui: one that isn't there would leave
// every count unread.
func TestWhichClientsAreRead(t *testing.T) {
	d := testDeps(t)
	for _, tc := range []struct {
		name string
		set  models.Settings
		want string
	}{
		{"nothing set up", models.Settings{}, ""},
		{"a fresh install", models.DefaultSettings(), "qui/1"},
		{"qui", models.Settings{QUIURL: "http://qui.invalid", QUIAPIKey: "k", QUIEnabledInstances: []int{2, 5}}, "qui/2 qui/5"},
		{"qBittorrent", models.Settings{QUIURL: "http://localhost:7476", QBittorrentURL: "http://qb.invalid"}, "qbittorrent"},
		{"Deluge", models.Settings{QUIURL: "http://localhost:7476", DelugeURL: "http://dl.invalid"}, "deluge"},
		{"qBittorrent and Deluge", models.Settings{QBittorrentURL: "http://qb.invalid", DelugeURL: "http://dl.invalid"}, "qbittorrent deluge"},
		{"both, with a key", models.Settings{QUIURL: "http://qui.invalid", QUIAPIKey: "k", QBittorrentURL: "http://qb.invalid"}, "qui/1 qbittorrent"},
		{"both, with an instance", models.Settings{QUIURL: "http://qui.invalid", QUIEnabledInstances: []int{3}, QBittorrentURL: "http://qb.invalid"}, "qui/3 qbittorrent"},
	} {
		var got []string
		for _, s := range torrentSources(d, tc.set) {
			got = append(got, s.id)
		}
		if g := strings.Join(got, " "); g != tc.want {
			t.Errorf("%s: read %q, want %q", tc.name, g, tc.want)
		}
	}
}

// ── The bar ─────────────────────────────────────────────────────────────────

func directBar(t *testing.T, d *Deps) map[string]any { t.Helper(); return barOf(t, d, "qbittorrent") }

func barOf(t *testing.T, d *Deps, id string) map[string]any {
	t.Helper()
	w := httptest.NewRecorder()
	for _, k := range directKinds {
		if k.id == id {
			directStats(d, k)(w, httptest.NewRequest("GET", "/api/"+id+"/stats", nil))
		}
	}
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestQBittorrentBar(t *testing.T) {
	qb := qbittest.New(t)
	qb.Torrents = manyTorrents()
	qb.State["up_info_speed"], qb.State["global_ratio"], qb.State["free_space_on_disk"] = 1500, "2.50", 7*gib
	d := directDeps(t, qb)
	want := map[string]any{"connection_status": "connected", "dl_info_speed": 0.0, "up_info_speed": 1500.0, "dl_rate_limit": 0.0,
		"up_rate_limit": 0.0, "use_alt_speed_limits": false, "free_space_on_disk": float64(7 * gib), "global_ratio": "2.50",
		"seeding": 7.0, "downloading": 1.0, "paused": 1.0, "errors": 1.0, "checking": 0.0, "queued": 0.0, "total_torrents": 10.0,
		"total_size": float64(9 * gib), "unregistered": nil, "need_seeding": nil}
	if got := directBar(t, d); !reflect.DeepEqual(got, want) {
		t.Errorf("before a refresh:\ngot  %v\nwant %v", got, want)
	}

	refreshQUI(d)
	want["unregistered"] = 2.0 // the one on a tracker that isn't here too
	want["need_seeding"] = bar(2, 1, map[string]any{"name": "alpha", "total": 2.0, "stopped": 1.0})
	if got := directBar(t, d); !reflect.DeepEqual(got, want) {
		t.Errorf("after one:\ngot  %v\nwant %v", got, want)
	}

	setStored(t, d, func(s *models.Settings) { s.QUIAlertsEnabled = false })
	want["unregistered"], want["need_seeding"] = nil, nil
	if got := directBar(t, d); !reflect.DeepEqual(got, want) {
		t.Errorf("with the counts off:\ngot  %v\nwant %v", got, want)
	}
}

// The bar is polled every few seconds and a pass runs every half hour. A
// password changed in qBittorrent must not have them lock everyone at this
// address out of it.
func TestQBittorrentsRefusalIsRemembered(t *testing.T) {
	qb := qbittest.New(t)
	d := directDeps(t, qb)
	refreshQUI(d)
	if n := qb.Logins(); n != 1 {
		t.Fatalf("%d logins, want 1", n)
	}
	qb.Set(func(s *qbittest.Server) { s.Pass = "another-made-up-one" })
	qb.Restart()
	for range 10 {
		if e := directBar(t, d)["error"]; e != "login_refused" {
			t.Fatalf("error = %v, want login_refused", e)
		}
		refreshQUI(d)
	}
	if n := qb.Logins(); n != 2 {
		t.Errorf("%d logins, want 2: the first, and one refused", n)
	}
	setStored(t, d, func(s *models.Settings) { s.QBittorrentPassword = "another-made-up-one" })
	if e := directBar(t, d)["error"]; e != nil {
		t.Errorf("with the new password: %v", e)
	}
}

func TestQBittorrentBarWithoutOne(t *testing.T) {
	d := testDeps(t)
	if e := directBar(t, d)["error"]; e != "not_connected" {
		t.Errorf("error = %v, want not_connected", e)
	}
}

// A page elsewhere can't have Yata contact qBittorrent.
func TestQBittorrentStatsRefusesCrossSite(t *testing.T) {
	qb := qbittest.New(t)
	d := directDeps(t, qb)
	req := httptest.NewRequest(http.MethodGet, "/api/qbittorrent/stats", nil)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	NewRouter(d).ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || len(qb.Requests()) != 0 {
		t.Errorf("status %d, sent %v; want 403 and nothing sent", rec.Code, qb.Requests())
	}
}

// ── Connecting ──────────────────────────────────────────────────────────────

func connect(t *testing.T, router http.Handler, url, user, pass string) (int, map[string]any) {
	t.Helper()
	code, body := postIntegration(t, router, "/api/qbittorrent/connect", map[string]string{"url": url, "username": user, "password": pass})
	quiWork.Wait()
	return code, body
}

func TestConnectingSavesOnlyWhatWorked(t *testing.T) {
	qb := qbittest.New(t)
	qb.Torrents = manyTorrents()[:3]
	d := needDeps(t, newTorrentQUI(t))
	setStored(t, d, func(s *models.Settings) { s.QUIURL, s.QUIEnabledInstances = "", nil })
	router := NewRouter(d)

	code, body := connect(t, router, qb.URL, "alice", "wrong")
	if s := d.Cfg.Settings(); code != http.StatusBadGateway || body["error"] != "login_refused" || s.QBittorrentURL != "" || s.QBittorrentPassword != "" {
		t.Errorf("wrong password: %d %v, stored %q", code, body, s.QBittorrentURL)
	}
	code, body = connect(t, router, qb.URL+"/#/torrents", " alice ", qb.Pass)
	if code != http.StatusOK || body["version"] != "v5.1.4" {
		t.Fatalf("%d %v", code, body)
	}
	s := d.Cfg.Settings()
	if s.QBittorrentURL != qb.URL || s.QBittorrentUsername != "alice" || s.QBittorrentPassword != qb.Pass {
		t.Errorf("stored %q %q", s.QBittorrentURL, s.QBittorrentUsername)
	}
	// Its torrents were read at once, over the login that was just tried.
	if got := quiLayer(t, d)["seed_size"]; got != "3.00 GiB" {
		t.Errorf("seed_size = %v, want 3.00 GiB without waiting for a refresh", got)
	}
	if n := qb.Logins(); n != 2 {
		t.Errorf("%d logins, want 2", n)
	}

	// The page shows the mask, and sends it back for "the one you have".
	if code, body := connect(t, router, qb.URL+"/", "alice", maskedKey); code != http.StatusOK {
		t.Errorf("again, with the mask: %d %v", code, body)
	}
	if got := d.Cfg.Settings().QBittorrentPassword; got != qb.Pass {
		t.Error("the mask was stored as the password")
	}

	// Disconnecting takes what it reported with it.
	if rec := patchSettingsRaw(t, router, http.MethodPatch, `{"qbittorrent_url":"","qbittorrent_username":""}`); rec.Code != http.StatusOK {
		t.Fatal(rec.Code)
	}
	quiWork.Wait()
	if s := d.Cfg.Settings(); s.QBittorrentPassword != "" {
		t.Error("the password outlived the address it was for")
	}
	if got := quiLayer(t, d); len(got) != 0 {
		t.Errorf("left behind: %v", got)
	}
}

// Connect tries again after a refusal: the password may have been put right in
// qBittorrent instead.
func TestConnectingAgainAfterARefusal(t *testing.T) {
	qb := qbittest.New(t)
	qb.Torrents = manyTorrents()[:1]
	d := directDeps(t, qb)
	right := qb.Pass
	qb.Set(func(s *qbittest.Server) { s.Pass = "another-made-up-one" })
	if e := directBar(t, d)["error"]; e != "login_refused" {
		t.Fatal(e)
	}
	qb.Set(func(s *qbittest.Server) { s.Pass = right })
	if e := directBar(t, d)["error"]; e != "login_refused" {
		t.Fatalf("tried again by itself: %v", e)
	}
	if code, body := connect(t, NewRouter(d), qb.URL, qb.User, maskedKey); code != http.StatusOK {
		t.Fatalf("%d %v", code, body)
	}
	if e := directBar(t, d)["error"]; e != nil {
		t.Errorf("after connecting: %v", e)
	}
	// Nothing in the settings changed, but its torrents are read at once.
	if got := quiLayer(t, d)["seed_size"]; got != "1.00 GiB" {
		t.Errorf("seed_size = %v, want 1.00 GiB without waiting for a refresh", got)
	}
}

// The stored password goes nowhere but the stored address.
func TestConnectingElsewhereNeedsThePassword(t *testing.T) {
	d := testDeps(t)
	storeIntegrationSecrets(t, d)
	router := NewRouter(d)
	other := newCollector(t)
	for _, pass := range []string{maskedKey, ""} {
		connect(t, router, other.srv.URL, "alice", pass)
		if other.gotForm != "" || other.gotAuth != "" {
			t.Errorf("password %q: sent %q %q to another address", pass, other.gotForm, other.gotAuth)
		}
	}
	code, body := connect(t, router, other.srv.URL, "alice", maskedKey)
	if code != http.StatusBadRequest || body["error"] != "password_needed" {
		t.Errorf("%d %v, want password_needed", code, body)
	}
	if got := d.Cfg.Settings().QBittorrentURL; got != "http://qbittorrent.internal:8080" {
		t.Errorf("address is now %q", got)
	}
}

func TestDirectAddress(t *testing.T) {
	for in, want := range map[string]string{
		"http://localhost:8080":                       "http://localhost:8080",
		" localhost:8080 ":                            "http://localhost:8080",
		"192.0.2.7:8080/":                             "http://192.0.2.7:8080",
		"https://qb.example/web/#/torrents?sort=name": "https://qb.example/web",
		"http://alice:pw@localhost:8080/?x=1":         "http://localhost:8080",
		"http://[2001:db8::1]:8080/":                  "http://[2001:db8::1]:8080",
	} {
		if got, err := directAddress(in); err != nil || got != want {
			t.Errorf("%q → %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "  ", "file:///etc/passwd", "ftp://localhost", "http://"} {
		if got, err := directAddress(in); err == nil {
			t.Errorf("%q → %q, want it refused", in, got)
		}
	}
}
