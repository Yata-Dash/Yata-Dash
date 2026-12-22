package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/Yata-Dash/Yata-Dash/internal/deluge/delugetest"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/qbittorrent/qbittest"
)

// The list of torrent clients: adding, changing and removing them, and what
// several of a kind add up to. The kinds have tests of their own.

// listedQUI is a qui with these instances, as /api/instances answers.
func listedQUI(t *testing.T, instances string) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Header.Get("X-API-Key") != "made-up-key":
			w.WriteHeader(http.StatusUnauthorized)
		case r.URL.Path == "/api/instances":
			fmt.Fprint(w, instances)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func TestAddingClients(t *testing.T) {
	d := testDeps(t)
	router := NewRouter(d)
	qb, dl := qbittest.New(t), delugetest.New(t)
	qui := listedQUI(t, `[{"id":4,"name":"Home"},{"id":2,"name":"Old","isActive":false},{"id":7,"name":"VPS","isActive":true}]`)
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "<html>") }))
	t.Cleanup(page.Close)
	other := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(other.Close)
	add := func(body map[string]any) (int, map[string]any) {
		t.Helper()
		return sendClient(t, router, http.MethodPost, "", body)
	}

	// Nothing is saved until the login works.
	for body, want := range map[*map[string]any]string{
		{"kind": "rtorrent", "url": qb.URL}:                                 "kind and url are required",
		{"kind": "qui"}:                                                     "kind and url are required",
		{"kind": "qui", "password": "made-up-key"}:                          "a username or password needs the url it is for",
		{"kind": "qui", "url": qui.URL, "password": "wrong"}:                "http_401",
		{"kind": "qui", "url": qui.URL}:                                     "login_needed",
		{"kind": "qui", "url": qui.URL, "password": maskedKey}:              "password_needed",
		{"kind": "qui", "url": page.URL, "password": "made-up-key"}:         "not_qui",
		{"kind": "qui", "url": other.URL, "password": "made-up-key"}:        "not_qui",
		{"kind": "deluge", "url": dl.URL, "password": "wrong"}:              "login_refused",
		{"kind": "qui", "url": qui.URL, "password": "x", "id": "of my own"}: "invalid JSON",
	} {
		if code, out := add(*body); code < 400 || out["error"] != want {
			t.Errorf("%v: %d %v, want %q", *body, code, out["error"], want)
		}
	}
	if got := d.Cfg.Settings().TorrentClients; len(got) != 0 {
		t.Fatalf("saved %+v", got)
	}

	// Any number of any kind, told apart by name.
	for _, tc := range []struct {
		body map[string]any
		want string
	}{
		{map[string]any{"kind": "qui", "url": qui.URL + "/", "password": " made-up-key ", "username": "alice"}, "qui"},
		{map[string]any{"kind": "qbittorrent", "url": qb.URL, "username": qb.User, "password": qb.Pass}, "qBittorrent"},
		{map[string]any{"kind": "qbittorrent", "url": qb.URL, "username": qb.User, "password": qb.Pass}, "qBittorrent 2"},
		{map[string]any{"kind": "qbittorrent", "url": qb.URL, "username": qb.User, "password": qb.Pass, "name": " Music ", "bar": false}, "Music"},
		{map[string]any{"kind": "deluge", "url": dl.URL, "password": dl.Pass, "name": " "}, "Deluge"},
	} {
		code, out := add(tc.body)
		if code != http.StatusOK {
			t.Fatalf("%s: %d %v", tc.want, code, out)
		}
		list := out["torrent_clients"].([]any)
		last := list[len(list)-1].(map[string]any)
		if last["name"] != tc.want || last["id"] != out["id"] || last["password"] != maskedKey || last["enabled"] != true {
			t.Errorf("added %v, want %q", last, tc.want)
		}
	}
	got := d.Cfg.Settings().TorrentClients
	if len(got) != 5 || got[0].URL != qui.URL || got[0].Password != "made-up-key" || got[0].Username != "" || got[3].Bar || !got[4].Bar {
		t.Errorf("stored %+v", maskClients(got))
	}
	// All a qui has that is switched on there.
	if !reflect.DeepEqual(got[0].Instances, []int{4, 7}) {
		t.Errorf("instances %v, want 4 and 7", got[0].Instances)
	}
	ids := map[string]bool{}
	for _, c := range got {
		ids[c.ID] = true
	}
	if len(ids) != 5 {
		t.Errorf("ids repeat: %v", ids)
	}
}

func TestChangingAClient(t *testing.T) {
	d := testDeps(t)
	router := NewRouter(d)
	two := quiAt("http://qui.invalid:7476", "stored-key", 1, 2)
	setStored(t, d, clientsAre(two, delugeAt("http://dl.invalid", "stored-pw")))
	for _, tc := range []struct {
		body   map[string]any
		change func(*models.TorrentClient)
	}{
		{map[string]any{"name": " Home "}, func(c *models.TorrentClient) { c.Name = "Home" }},
		{map[string]any{"bar": false}, func(c *models.TorrentClient) { c.Bar = false }},
		{map[string]any{"instances": []int{3, 1, 3}}, func(c *models.TorrentClient) { c.Instances = []int{1, 3} }},
		{map[string]any{"enabled": false}, func(c *models.TorrentClient) { c.Enabled = false }},
		{map[string]any{"name": ""}, func(c *models.TorrentClient) { c.Name = "qui" }},
	} {
		want := storedClient(t, d, "qui")
		tc.change(&want)
		if code, out := sendClient(t, router, http.MethodPatch, "/qui", tc.body); code != http.StatusOK {
			t.Fatalf("%v: %d %v", tc.body, code, out)
		}
		if got := storedClient(t, d, "qui"); !reflect.DeepEqual(got, want) {
			t.Errorf("%v:\ngot  %+v\nwant %+v", tc.body, got, want)
		}
	}
	before := d.Cfg.Settings().TorrentClients
	for _, tc := range []struct {
		path string
		body map[string]any
		code int
	}{
		{"/qui", map[string]any{"instances": []int{}}, http.StatusBadRequest},
		{"/qui", map[string]any{"password": "typed"}, http.StatusBadRequest},
		{"/gone", map[string]any{"name": "x"}, http.StatusNotFound},
		{"/gone", map[string]any{"url": "http://qui.invalid:7476", "password": maskedKey}, http.StatusNotFound},
	} {
		if code, out := sendClient(t, router, http.MethodPatch, tc.path, tc.body); code != tc.code || out["error"] == nil {
			t.Errorf("%s %v: %d %v, want %d", tc.path, tc.body, code, out, tc.code)
		}
	}
	if got := d.Cfg.Settings().TorrentClients; !reflect.DeepEqual(got, before) {
		t.Errorf("a refused change was saved: %+v", got)
	}
	// Deleting takes that one only, and again is no error.
	for range 2 {
		if code, _ := sendClient(t, router, http.MethodDelete, "/qui", nil); code != http.StatusOK || onlyClient(t, d).ID != "deluge" {
			t.Errorf("delete: %d", code)
		}
	}
}

// Another qui's instances are its own; the same one keeps those chosen.
func TestReconnectingAQUI(t *testing.T) {
	d := testDeps(t)
	router := NewRouter(d)
	first, second := listedQUI(t, `[{"id":1},{"id":2},{"id":3}]`), listedQUI(t, `[{"id":8}]`)
	setStored(t, d, clientsAre(quiAt(first.URL+"/other", "made-up-key", 9)))
	if code, _ := sendClient(t, router, http.MethodPatch, "/qui", map[string]any{"url": first.URL, "password": maskedKey}); code != http.StatusOK ||
		!reflect.DeepEqual(storedClient(t, d, "qui").Instances, []int{1, 2, 3}) {
		t.Errorf("another qui behind the same proxy: status %d, instances %v", code, storedClient(t, d, "qui").Instances)
	}
	setStored(t, d, clientsAre(quiAt(first.URL, "made-up-key", 2)))
	for _, tc := range []struct {
		url, key string
		want     []int
	}{{first.URL + "/", maskedKey, []int{2}}, {second.URL, "made-up-key", []int{8}}} {
		code, out := sendClient(t, router, http.MethodPatch, "/qui", map[string]any{"url": tc.url, "password": tc.key})
		if got := storedClient(t, d, "qui"); code != http.StatusOK || !reflect.DeepEqual(got.Instances, tc.want) || got.Password != "made-up-key" || got.Name != "qui" {
			t.Errorf("%d %v: instances %v, want %v", code, out["error"], got.Instances, tc.want)
		}
	}
}

// One deleted in another tab while it is being connected stays deleted, and an
// import that puts something else under its id isn't given its login.
func TestReconnectingAClientThatIsDeleted(t *testing.T) {
	other := delugeAt("http://dl.invalid", "made-up-too")
	other.ID = "qui"
	for _, left := range [][]models.TorrentClient{{}, {other}} {
		d := testDeps(t)
		qui := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			setStored(t, d, clientsAre(left...))
			fmt.Fprint(w, `[{"id":1}]`)
		}))
		t.Cleanup(qui.Close)
		setStored(t, d, clientsAre(quiAt(qui.URL, "made-up-key", 1)))
		code, _ := sendClient(t, NewRouter(d), http.MethodPatch, "/qui", map[string]any{"url": qui.URL, "password": maskedKey})
		got := d.Cfg.Settings().TorrentClients
		if code != http.StatusNotFound || len(got) != len(left) || len(got) == 1 && got[0].URL != other.URL {
			t.Errorf("status %d, stored %+v", code, maskClients(got))
		}
	}
}

// An import can bring other clients, under ids that were another's.
func TestImportingOtherClients(t *testing.T) {
	qb := qbittest.New(t)
	qb.Torrents = manyTorrents()
	d := directDeps(t, qb)
	refreshQUI(d)
	if len(quiLayer(t, d)) == 0 {
		t.Fatal("nothing was read")
	}
	was := onlyClient(t, d)
	old, now := d.direct.client(was), was
	now.Kind = models.ClientDeluge
	exported, err := os.ReadFile(d.Cfg.Path())
	if err != nil {
		t.Fatal(err)
	}
	config := strings.Replace(string(exported), `"kind": "qbittorrent"`, `"kind": "deluge"`, 1)
	if rec := postJSON(t, NewRouter(d), "/api/config/import", config); rec.Code != http.StatusOK || onlyClient(t, d).Kind != now.Kind {
		t.Fatalf("import: %d %s", rec.Code, rec.Body)
	}
	quiWork.Wait()
	if got := quiLayer(t, d); len(got) != 0 {
		t.Errorf("the old one's numbers stay: %v", got)
	}
	if n, ok := d.quiNeeds.get(was.ID); ok {
		t.Errorf("and on its bar: %+v", n)
	}
	if d.direct.client(now) == old {
		t.Error("a Deluge is read as a qBittorrent")
	}
}

// An empty qui has answered: it doesn't hold up what another one says.
func TestAnEmptyQUIBesideAnother(t *testing.T) {
	q1, q2 := newTorrentQUI(t), newTorrentQUI(t)
	q1.instances["1"] = []seedTorrent{{Hash: "q", Tracker: "https://tracker.alpha.example/announce", State: "uploading", Progress: 1, Size: gib}}
	q2.instances["1"] = []seedTorrent{}
	d := seedDeps(t, q1, 1)
	second := quiAt(q2.URL, "")
	second.ID = "second"
	setStored(t, d, func(s *models.Settings) {
		s.TorrentClients, s.QUIAlertsEnabled = append(s.TorrentClients, second), true
	})
	refreshQUI(d)
	if n := storedCount(t, d, "qui_unregistered"); n != "0" {
		t.Errorf("unregistered = %q, want 0", n)
	}
}

// A client that is switched off isn't contacted, for its bar or anything else.
func TestAClientSwitchedOffIsLeftAlone(t *testing.T) {
	qb := qbittest.New(t)
	qb.Torrents = manyTorrents()
	d := directDeps(t, qb)
	router := NewRouter(d)
	refreshQUI(d)
	if code, _ := sendClient(t, router, http.MethodPatch, "/qbittorrent", map[string]any{"enabled": false}); code != http.StatusOK {
		t.Fatal(code)
	}
	asked := len(qb.Requests())
	refreshQUI(d)
	if e := barOf(t, d, "qbittorrent")["error"]; e != "not_connected" {
		t.Errorf("its bar: %v", e)
	}
	watchClients(d)
	if n := len(qb.Requests()); n != asked {
		t.Errorf("asked %d more times", n-asked)
	}
	if len(quiLayer(t, d)) != 0 || len(d.direct.held) != 0 {
		t.Errorf("left behind %v and %d connections", quiLayer(t, d), len(d.direct.held))
	}
}

// Two of a kind add up, whichever way they are reached. One that is connected
// twice counts once.
func TestSeveralClientsOfAKind(t *testing.T) {
	one, two := qbittest.New(t), qbittest.New(t)
	one.Torrents, two.Torrents = manyTorrents()[:2], []qbittest.Torrent{seeded("z", "alpha", "uploading", "")}
	d := directDeps(t, one)
	second, again := qbAt(two.URL, two.User, two.Pass), qbAt(strings.Replace(one.URL, "127.0.0.1", "localhost", 1), one.User, one.Pass)
	second.ID, again.ID = "two", "again"
	setStored(t, d, withClient(second))
	wantSeedSizes(t, d, map[string]string{"t1": "3.00 GiB"})
	setStored(t, d, withClient(again))
	wantSeedSizes(t, d, map[string]string{"t1": "3.00 GiB"})

	q1, q2 := newTorrentQUI(t), newTorrentQUI(t)
	mirror := seedTorrent{Hash: "m", Tracker: "https://alpha-mirror.example/announce", State: "uploading", Progress: 1, Size: gib}
	q1.instances["1"] = []seedTorrent{{Hash: "q", Tracker: "https://tracker.alpha.example/announce", State: "uploading", Progress: 1, Size: gib}}
	q2.instances["1"] = []seedTorrent{mirror}
	// A tracker's other domains are named in one qui, and used in the other too.
	q1.customs = func(w http.ResponseWriter) {
		fmt.Fprint(w, `[{"displayName":"Alpha","domains":["tracker.alpha.example","alpha-mirror.example"]}]`)
	}
	vps := quiAt(q2.URL, "")
	vps.ID = "vps"
	switchClients(t, d, quiAt(q1.URL, ""), vps)
	quiWork.Wait()
	wantSeedSizes(t, d, map[string]string{"t1": "2.00 GiB"})
	// The same instance of the same qui, connected twice.
	vps.URL = strings.Replace(q1.URL, "127.0.0.1", "localhost", 1)
	switchClients(t, d, quiAt(q1.URL, ""), vps)
	quiWork.Wait()
	wantSeedSizes(t, d, map[string]string{"t1": "1.00 GiB"})
	// One down: what they add up to is unknown, so it stands.
	vps.URL = q2.URL
	switchClients(t, d, quiAt(q1.URL, ""), vps)
	quiWork.Wait()
	q2.Close()
	wantSeedSizes(t, d, map[string]string{"t1": "2.00 GiB"})
}
