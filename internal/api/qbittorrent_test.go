package api

import (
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
		s.TorrentClients = []models.TorrentClient{qbAt(qb.URL, qb.User, qb.Pass)}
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
	if bar := barOf(t, d, "qbittorrent"); bar["unregistered"] != nil {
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
	setStored(t, d, withClient(quiAt(q.URL, "", 1)))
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
	setStored(t, d, withClient(quiAt(q.URL, "", 1)))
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
		more := seeded(fmt.Sprint("more", i), "beta", "uploading", "")
		qb.Torrents = append(qb.Torrents, more)
		q.instances["1"] = append(q.instances["1"], seedTorrent{Hash: fmt.Sprint("more", i), Added: 1_700_000_000, Tracker: "https://tracker.beta.example/announce", State: "uploading", Progress: 1})
	}
	d := directDeps(t, qb)
	setStored(t, d, withClient(quiAt(q.URL, "", 1)))
	want := func(when, w string) {
		t.Helper()
		refreshQUI(d)
		if n := storedCount(t, d, "qui_unregistered"); n != w {
			t.Errorf("%s: unregistered = %s, want %s", when, n, w)
		}
	}
	want("both read", "0") // qui's
	q.failPage = "1"
	if err := d.DB.SetClientMemory(nil); err != nil {
		t.Fatal(err)
	}
	want("not known to be the same", "0")
	// Once they have been, the one that can be read counts for both.
	q.failPage = ""
	want("both read again", "0")
	q.failPage = "1"
	want("known to be the same", "1")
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
		{"a copy that went its own way", at(1, "abx"), at(1, "abcde"), false},
		{"and the other way round", at(1, "abcde"), at(1, "abx"), false},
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

func TestWhichClientsAreRead(t *testing.T) {
	d := testDeps(t)
	qui, qb, dl := quiAt("http://qui.invalid", "k", 2, 5), qbAt("http://qb.invalid", "", ""), delugeAt("http://dl.invalid", "")
	off, noBar, second := qb, dl, quiAt("http://vps.invalid", "k2")
	off.Enabled, noBar.Bar, second.ID = false, false, "vps"
	for _, tc := range []struct {
		name string
		set  models.Settings
		want string
	}{
		{"a fresh install", models.DefaultSettings(), ""},
		{"qui", models.Settings{TorrentClients: []models.TorrentClient{qui}}, "qui/2 qui/5"},
		{"one of each", models.Settings{TorrentClients: []models.TorrentClient{qb, qui, dl}}, "qbittorrent qui/2 qui/5 deluge"},
		{"two quis", models.Settings{TorrentClients: []models.TorrentClient{qui, second}}, "qui/2 qui/5 vps/1"},
		{"one switched off", models.Settings{TorrentClients: []models.TorrentClient{off, dl}}, "deluge"},
		{"one without its bar", models.Settings{TorrentClients: []models.TorrentClient{noBar}}, "deluge"},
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

func TestQBittorrentBar(t *testing.T) {
	qb := qbittest.New(t)
	qb.Torrents = manyTorrents()
	qb.State["up_info_speed"], qb.State["global_ratio"], qb.State["free_space_on_disk"] = 1500, "2.50", 7*gib
	d := directDeps(t, qb)
	want := map[string]any{"connection_status": "connected", "dl_info_speed": 0.0, "up_info_speed": 1500.0, "dl_rate_limit": 0.0,
		"up_rate_limit": 0.0, "use_alt_speed_limits": false, "free_space_on_disk": float64(7 * gib), "global_ratio": "2.50",
		"seeding": 7.0, "downloading": 1.0, "paused": 1.0, "errors": 1.0, "checking": 0.0, "queued": 0.0, "total_torrents": 10.0,
		"total_size": float64(9 * gib), "unregistered": nil, "need_seeding": nil}
	if got := barOf(t, d, "qbittorrent"); !reflect.DeepEqual(got, want) {
		t.Errorf("before a refresh:\ngot  %v\nwant %v", got, want)
	}

	refreshQUI(d)
	want["unregistered"] = 2.0 // the one on a tracker that isn't here too
	want["need_seeding"] = bar(2, 1, map[string]any{"name": "alpha", "total": 2.0, "stopped": 1.0})
	if got := barOf(t, d, "qbittorrent"); !reflect.DeepEqual(got, want) {
		t.Errorf("after one:\ngot  %v\nwant %v", got, want)
	}

	setStored(t, d, func(s *models.Settings) { s.QUIAlertsEnabled = false })
	want["unregistered"], want["need_seeding"] = nil, nil
	if got := barOf(t, d, "qbittorrent"); !reflect.DeepEqual(got, want) {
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
		if e := barOf(t, d, "qbittorrent")["error"]; e != "login_refused" {
			t.Fatalf("error = %v, want login_refused", e)
		}
		refreshQUI(d)
	}
	if n := qb.Logins(); n != 2 {
		t.Errorf("%d logins, want 2: the first, and one refused", n)
	}
	setStored(t, d, func(s *models.Settings) { s.TorrentClients[0].Password = "another-made-up-one" })
	if e := barOf(t, d, "qbittorrent")["error"]; e != nil {
		t.Errorf("with the new password: %v", e)
	}
}

func TestQBittorrentBarWithoutOne(t *testing.T) {
	d := testDeps(t)
	if e := barOf(t, d, "qbittorrent")["error"]; e != "not_connected" {
		t.Errorf("error = %v, want not_connected", e)
	}
}

// A page elsewhere can't have Yata contact qBittorrent.
func TestQBittorrentStatsRefusesCrossSite(t *testing.T) {
	qb := qbittest.New(t)
	d := directDeps(t, qb)
	req := httptest.NewRequest(http.MethodGet, "/api/clients/qbittorrent/stats", nil)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	NewRouter(d).ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || len(qb.Requests()) != 0 {
		t.Errorf("status %d, sent %v; want 403 and nothing sent", rec.Code, qb.Requests())
	}
}

// ── Connecting ──────────────────────────────────────────────────────────────

// connectQB connects to a qBittorrent: the one there is, or a new one.
func connectQB(t *testing.T, d *Deps, router http.Handler, url, user, pass string) (int, map[string]any) {
	t.Helper()
	req := map[string]any{"url": url, "username": user, "password": pass}
	for _, c := range d.Cfg.Settings().TorrentClients {
		if c.Kind == models.ClientQBittorrent {
			return sendClient(t, router, http.MethodPatch, "/"+c.ID, req)
		}
	}
	req["kind"] = "qbittorrent"
	return sendClient(t, router, http.MethodPost, "", req)
}

func TestConnectingSavesOnlyWhatWorked(t *testing.T) {
	qb := qbittest.New(t)
	qb.Torrents = manyTorrents()[:3]
	d := needDeps(t, newTorrentQUI(t))
	setStored(t, d, clientsAre())
	router := NewRouter(d)

	code, body := connectQB(t, d, router, qb.URL, "alice", "wrong")
	if n := len(d.Cfg.Settings().TorrentClients); code != http.StatusBadGateway || body["error"] != "login_refused" || n != 0 {
		t.Errorf("wrong password: %d %v, %d stored", code, body, n)
	}
	code, body = connectQB(t, d, router, qb.URL+"/#/torrents", " alice ", qb.Pass)
	if code != http.StatusOK || body["version"] != "v5.1.4" {
		t.Fatalf("%d %v", code, body)
	}
	if c := onlyClient(t, d); c.URL != qb.URL || c.Username != "alice" || c.Password != qb.Pass || body["id"] != c.ID {
		t.Errorf("stored %q %q as %q, told %v", c.URL, c.Username, c.ID, body["id"])
	}
	// Its torrents were read at once, over the login that was just tried.
	if got := quiLayer(t, d)["seed_size"]; got != "3.00 GiB" {
		t.Errorf("seed_size = %v, want 3.00 GiB without waiting for a refresh", got)
	}
	if n := qb.Logins(); n != 2 {
		t.Errorf("%d logins, want 2", n)
	}

	// The page shows the mask, and sends it back for "the one you have".
	if code, body := connectQB(t, d, router, qb.URL+"/", "alice", maskedKey); code != http.StatusOK {
		t.Errorf("again, with the mask: %d %v", code, body)
	}
	if got := onlyClient(t, d).Password; got != qb.Pass {
		t.Error("the mask was stored as the password")
	}

	// Switched off or deleted, it takes what it reported with it.
	path := "/" + onlyClient(t, d).ID
	if code, _ := sendClient(t, router, http.MethodPatch, path, map[string]any{"enabled": false}); code != http.StatusOK || len(quiLayer(t, d)) != 0 {
		t.Errorf("switched off: %d, left behind %v", code, quiLayer(t, d))
	}
	if code, _ := sendClient(t, router, http.MethodPatch, path, map[string]any{"enabled": true}); code != http.StatusOK || quiLayer(t, d)["seed_size"] != "3.00 GiB" {
		t.Errorf("switched on again: %d, %v", code, quiLayer(t, d))
	}
	if code, _ := sendClient(t, router, http.MethodDelete, path, nil); code != http.StatusOK || len(d.Cfg.Settings().TorrentClients) != 0 {
		t.Fatal(code)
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
	if e := barOf(t, d, "qbittorrent")["error"]; e != "login_refused" {
		t.Fatal(e)
	}
	qb.Set(func(s *qbittest.Server) { s.Pass = right })
	if e := barOf(t, d, "qbittorrent")["error"]; e != "login_refused" {
		t.Fatalf("tried again by itself: %v", e)
	}
	if code, body := connectQB(t, d, NewRouter(d), qb.URL, qb.User, maskedKey); code != http.StatusOK {
		t.Fatalf("%d %v", code, body)
	}
	if e := barOf(t, d, "qbittorrent")["error"]; e != nil {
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
		connectQB(t, d, router, other.srv.URL, "alice", pass)
		if other.gotForm != "" || other.gotAuth != "" {
			t.Errorf("password %q: sent %q %q to another address", pass, other.gotForm, other.gotAuth)
		}
	}
	code, body := connectQB(t, d, router, other.srv.URL, "alice", maskedKey)
	if code != http.StatusBadRequest || body["error"] != "password_needed" {
		t.Errorf("%d %v, want password_needed", code, body)
	}
	if got := storedClient(t, d, "qbittorrent").URL; got != "http://qbittorrent.internal:8080" {
		t.Errorf("address is now %q", got)
	}
}

func TestClientAddress(t *testing.T) {
	for in, want := range map[string]string{
		"http://localhost:8080":                       "http://localhost:8080",
		" localhost:8080 ":                            "http://localhost:8080",
		"192.0.2.7:8080/":                             "http://192.0.2.7:8080",
		"https://qb.example/web/#/torrents?sort=name": "https://qb.example/web",
		"http://alice:pw@localhost:8080/?x=1":         "http://localhost:8080",
		"http://[2001:db8::1]:8080/":                  "http://[2001:db8::1]:8080",
	} {
		if got, err := clientAddress(in); err != nil || got != want {
			t.Errorf("%q → %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "  ", "file:///etc/passwd", "ftp://localhost", "http://"} {
		if got, err := clientAddress(in); err == nil {
			t.Errorf("%q → %q, want it refused", in, got)
		}
	}
}
