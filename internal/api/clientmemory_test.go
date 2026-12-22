package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Yata-Dash/Yata-Dash/internal/deluge/delugetest"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/qbittorrent/qbittest"
	"github.com/Yata-Dash/Yata-Dash/internal/store"
)

// filmsAndMusic is a qBittorrent with a torrent on Alpha, and another with one
// on Beta, each of a gibibyte.
func filmsAndMusic(t *testing.T) (d *Deps, films, music *qbittest.Server) {
	t.Helper()
	films, music = qbittest.New(t), qbittest.New(t)
	films.Torrents = []qbittest.Torrent{seeded("a", "alpha", "uploading", "")}
	music.Torrents = []qbittest.Torrent{seeded("b", "beta", "uploading", "timed out")}
	d = directDeps(t, films)
	second := qbAt(music.URL, music.User, music.Pass)
	second.ID = "music"
	setStored(t, d, withClient(second))
	return d, films, music
}

func addTo(s *qbittest.Server, more ...qbittest.Torrent) {
	s.Set(func(s *qbittest.Server) { s.Torrents = append(s.Torrents, more...) })
}

func TestAClientThatIsDownHoldsUpOnlyItsOwnTrackers(t *testing.T) {
	d, films, music := filmsAndMusic(t)
	average := fmt.Sprint(10 * daySeconds)
	alpha := func(unregistered int, size, short string) map[string]string {
		return counts(unregistered, 0, 0, 0, "seed_size", size, "avg_seed_time", average, "qui_seed_needed", short, "qui_seed_stopped", "0")
	}
	beta := counts(0, 1, 0, 0, "seed_size", "1.00 GiB", "avg_seed_time", average)
	wantLayer(t, d, "t1", alpha(0, "1.00 GiB", "0"))
	wantLayer(t, d, "t2", beta)

	music.Close()
	addTo(films, seeded("c", "alpha", "uploading", ""), seeded("d", "alpha", "uploading", "Unregistered torrent"))
	wantLayer(t, d, "t1", alpha(1, "2.00 GiB", "0"))
	wantLayer(t, d, "t2", beta)
	wantLayer(t, d, "t3", counts(0, 0, 0, 0))
	// What it held is still known the next time.
	addTo(films, seeded("f", "alpha", "uploading", "Unregistered torrent"))
	wantLayer(t, d, "t1", alpha(2, "2.00 GiB", "0"))
	wantLayer(t, d, "t2", beta)
	// The other has some there too by now: that isn't all of it.
	addTo(films, seeded("e", "beta", "uploading", "Unregistered torrent"))
	wantLayer(t, d, "t2", beta)
}

// Where it had torrents isn't known of one that was never read, that is another
// one by now, or that couldn't say of all of them.
func TestAClientThatCouldHoldAnything(t *testing.T) {
	for name, change := range map[string]func(*Deps, *qbittest.Server){
		"never read": func(d *Deps, _ *qbittest.Server) { _ = d.DB.SetClientMemory(nil) },
		"another by now": func(d *Deps, _ *qbittest.Server) {
			_, _, _ = d.Cfg.PatchSettings(func(s *models.Settings) error { s.TorrentClients[1].URL = "http://127.0.0.1:1"; return nil })
		},
		"no tracker named": func(d *Deps, music *qbittest.Server) {
			addTo(music, qbittest.Torrent{"hash": "x", "tracker": "", "trackers_count": 2, "state": "stalledUP", "size": gib, "progress": 1})
			refreshQUI(d)
		},
	} {
		d, films, music := filmsAndMusic(t)
		wantSeedSizes(t, d, map[string]string{"t1": "1.00 GiB"})
		change(d, music)
		music.Close()
		films.Set(func(s *qbittest.Server) {
			s.Torrents = []qbittest.Torrent{seeded("a", "alpha", "uploading", "Unregistered torrent")}
		})
		refreshQUI(d)
		if n := storedCount(t, d, "qui_unregistered"); n != "0" {
			t.Errorf("%s: unregistered = %s, want the last 0", name, n)
		}
		wantSeedSizes(t, d, map[string]string{"t1": "1.00 GiB"})
	}
}

// A client connected twice is read whole as long as one way works.
func TestAClientConnectedTwiceWithOneWayDown(t *testing.T) {
	q, qb := newTorrentQUI(t), qbittest.New(t)
	qb.Torrents = []qbittest.Torrent{seeded("a", "alpha", "uploading", ""), seeded("b", "alpha-mirror", "uploading", "")}
	q.instances["1"] = asQUIHas(qb.Torrents)
	q.customs = func(w http.ResponseWriter) {
		fmt.Fprint(w, `[{"domains":["tracker.alpha.example","alpha-mirror.example"]}]`)
	}
	d := directDeps(t, qb)
	setStored(t, d, withClient(quiAt(q.URL, "", 1)))
	want := func(size, unregistered string) {
		t.Helper()
		wantSeedSizes(t, d, map[string]string{"t1": size})
		if n := storedCount(t, d, "qui_unregistered"); n != unregistered {
			t.Errorf("unregistered = %s, want %s", n, unregistered)
		}
	}
	want("2.00 GiB", "0")

	was := q.instances["1"]
	delete(q.instances, "1")
	addTo(qb, seeded("c", "alpha", "uploading", ""), seeded("d", "alpha", "uploading", "Unregistered torrent"))
	want("3.00 GiB", "1")
	addTo(qb, seeded("e", "alpha", "uploading", "Unregistered torrent")) // and the next time
	want("3.00 GiB", "2")

	q.instances["1"] = append(was, asQUIHas([]qbittest.Torrent{seeded("c", "alpha", "uploading", "")})...)
	want("3.00 GiB", "0")
	// Not the same any more: then neither is read for the other.
	qb.Set(func(s *qbittest.Server) { s.Torrents = []qbittest.Torrent{seeded("z", "alpha", "uploading", "")} })
	want("4.00 GiB", "0")
	delete(q.instances, "1")
	addTo(qb, seeded("y", "alpha", "uploading", "Unregistered torrent"))
	want("4.00 GiB", "0")
}

func TestAClientConnectedTwiceWithTheDirectWayDown(t *testing.T) {
	q, qb := newTorrentQUI(t), qbittest.New(t)
	qb.Torrents = []qbittest.Torrent{seeded("a", "alpha", "uploading", ""), seeded("b", "alpha", "uploading", "")}
	q.instances["1"] = asQUIHas(qb.Torrents)
	d := directDeps(t, qb)
	setStored(t, d, withClient(quiAt(q.URL, "", 1)))
	wantSeedSizes(t, d, map[string]string{"t1": "2.00 GiB"})
	qb.Close()
	q.instances["1"] = q.instances["1"][1:]
	wantSeedSizes(t, d, map[string]string{"t1": "1.00 GiB"})
}

// quiCutShort is a qui whose torrents can't all be read, though it says that one
// on Alpha is unregistered.
func quiCutShort(t *testing.T) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/tracker-customizations":
			fmt.Fprint(w, `[]`)
		case r.URL.Query().Get("page") == "0": // the filtered list too
			fmt.Fprint(w, `{"counts":{"status":{"unregistered":1}},"total":2,"torrents":[{"hash":"a","tracker":"https://tracker.alpha.example/announce"}]}`)
		default:
			http.Error(w, "boom", http.StatusInternalServerError)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

// Its problem counts are known without its torrents, unless another client could
// be the same one.
func TestProblemCountsWithoutTheTorrents(t *testing.T) {
	qui := quiCutShort(t)
	qb := qbittest.New(t)
	qb.Torrents = []qbittest.Torrent{seeded("a", "alpha", "uploading", "Unregistered torrent")}
	direct := qbAt(qb.URL, qb.User, qb.Pass)
	second, third := quiAt(qui.URL, ""), newTorrentQUI(t)
	second.ID = "second"
	third.instances["1"] = []seedTorrent{{Hash: "x", Tracker: "https://tracker.alpha.example/announce", State: "uploading", Progress: 1}}
	for _, tc := range []struct {
		name    string
		clients []models.TorrentClient
		memory  map[string]string
		want    string
	}{
		{"alone", []models.TorrentClient{quiAt(qui.URL, "")}, nil, "1"},
		{"beside one it could be", []models.TorrentClient{quiAt(qui.URL, ""), direct}, nil, "<nil>"},
		{"after one it could be", []models.TorrentClient{quiAt(third.URL, ""), second}, nil, "<nil>"},
		{"known to be the other", []models.TorrentClient{quiAt(qui.URL, ""), direct},
			map[string]string{
				"qui/1":       fmt.Sprintf(`{"of":%q}`, clientKey(quiAt(qui.URL, ""))),
				"qbittorrent": fmt.Sprintf(`{"of":%q,"same":"qui/1"}`, clientKey(direct)),
			}, "1"},
	} {
		d := needDeps(t, newTorrentQUI(t))
		setStored(t, d, clientsAre(tc.clients...))
		if err := d.DB.SetClientMemory(tc.memory); err != nil {
			t.Fatal(err)
		}
		refreshQUI(d)
		if n := storedCount(t, d, "qui_unregistered"); n != tc.want {
			t.Errorf("%s: unregistered = %s, want %s", tc.name, n, tc.want)
		}
	}
}

// Seed sizes wait for qui's customizations until they have been read once.
func TestSeedSizesWaitForTheFirstCustomizations(t *testing.T) {
	q := newTorrentQUI(t)
	q.instances["1"] = []seedTorrent{{Hash: "a", Tracker: "https://tracker.alpha.example/a", State: "stalledUP", Progress: 1, Size: gib}}
	q.customs = func(w http.ResponseWriter) { http.Error(w, "hiccup", http.StatusInternalServerError) }
	d := seedDeps(t, q, 1)
	if err := d.Stats.SaveQUI("t1", map[string]any{"seed_size": "3.00 GiB"}); err != nil {
		t.Fatal(err)
	}
	wantSeedSizes(t, d, map[string]string{"t1": "3.00 GiB"})
	q.customs = func(w http.ResponseWriter) { fmt.Fprint(w, `[]`) }
	wantSeedSizes(t, d, map[string]string{"t1": "1.00 GiB"})
}

// Problem counts that couldn't be read are missing on that client's trackers.
func TestUnreadProblemCountsHoldUpOnlyTheirTrackers(t *testing.T) {
	qui := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Query().Get("filters") != "":
			http.Error(w, "boom", http.StatusInternalServerError)
		case r.URL.Path == "/api/tracker-customizations":
			fmt.Fprint(w, `[]`)
		default:
			fmt.Fprint(w, `{"counts":{"status":{"unregistered":1}},"total":1,"torrents":[{"hash":"z","tracker":"https://tracker.beta.example/announce","state":"stalledUP","progress":1,"size":1}]}`)
		}
	}))
	t.Cleanup(qui.Close)
	dl := delugetest.New(t)
	d := needDeps(t, newTorrentQUI(t))
	setStored(t, d, clientsAre(quiAt(qui.URL, "", 1), delugeAt(dl.URL, dl.Pass)))
	refreshQUI(d)
	if n := storedCount(t, d, "qui_unregistered"); n != "0" {
		t.Errorf("on a tracker it has nothing on: %q, want 0", n)
	}
	if layer, _ := d.DB.Layer("t2", string(models.SourceQUI)); layer["qui_unregistered"].Value != nil {
		t.Errorf("on its own: %v, want none", layer["qui_unregistered"].Value)
	}
}

// Nor does a client that can't say what its trackers answer keep the others'
// counts off trackers it has nothing on.
func TestAClientWithoutHealthBesideOneWithIt(t *testing.T) {
	d, _, music := filmsAndMusic(t)
	music.Set(func(s *qbittest.Server) { s.Version = "v4.6.7" })
	refreshQUI(d)
	if n := storedCount(t, d, "qui_unregistered"); n != "0" {
		t.Errorf("Alpha: %q, want 0", n)
	}
	if layer, _ := d.DB.Layer("t2", string(models.SourceQUI)); layer["qui_unregistered"].Value != nil || layer["qui_errored"].Value == nil {
		t.Errorf("Beta: %v", layer)
	}
}

// What is kept goes with its client, and has no login in it.
func TestWhatIsKeptOfClients(t *testing.T) {
	d, _, _ := filmsAndMusic(t)
	setStored(t, d, func(s *models.Settings) {
		s.TorrentClients[0].URL = strings.Replace(s.TorrentClients[0].URL, "http://", "http://alice:made-up-secret@", 1)
	})
	refreshQUI(d)
	kept, err := d.DB.ClientMemory()
	if err != nil || len(kept) != 2 || strings.Contains(fmt.Sprint(kept), "made-up-secret") {
		t.Errorf("kept %v, %v", kept, err)
	}
	setStored(t, d, func(s *models.Settings) { s.TorrentClients = s.TorrentClients[1:] })
	refreshQUI(d)
	if kept, _ = d.DB.ClientMemory(); len(kept) != 1 || !strings.Contains(kept["music"], `"hosts":["tracker.beta.example"]`) {
		t.Errorf("kept %v", kept)
	}
	setStored(t, d, clientsAre())
	refreshQUI(d)
	if kept, _ = d.DB.ClientMemory(); len(kept) != 0 {
		t.Errorf("kept without a client: %v", kept)
	}
}

// Two that were the same aren't by now if either has another address.
func TestAClientConnectedTwiceUntilOneMoves(t *testing.T) {
	q, qb := newTorrentQUI(t), qbittest.New(t)
	qb.Torrents = []qbittest.Torrent{seeded("a", "alpha", "uploading", ""), seeded("b", "alpha", "uploading", "")}
	q.instances["1"] = asQUIHas(qb.Torrents)
	d := directDeps(t, qb)
	setStored(t, d, withClient(quiAt(q.URL, "", 1)))
	refreshQUI(d)
	setStored(t, d, func(s *models.Settings) { s.TorrentClients[1].URL = "http://127.0.0.1:1" })
	addTo(qb, seeded("c", "alpha", "uploading", "Unregistered torrent"))
	for range 2 {
		refreshQUI(d)
		if n := storedCount(t, d, "qui_unregistered"); n != "0" {
			t.Errorf("unregistered = %s, want the last 0", n)
		}
	}
}

// A backup needn't hold just what the one it is for does, so what it has is only
// added to what is kept of that one.
func TestWhatIsKeptWhileABackupStandsIn(t *testing.T) {
	d, q, qb := quiAndBackup(t)
	hosts := func(want ...string) {
		t.Helper()
		refreshQUI(d)
		got := recallClients(d, d.Cfg.Settings())["qui/1"]
		if !reflect.DeepEqual(got.Hosts, want) || got.Same != "" {
			t.Errorf("kept %+v, want %q", got, want)
		}
	}
	qb.Set(func(s *qbittest.Server) { s.Torrents = []qbittest.Torrent{seeded("x", "gamma", "uploading", "")} })
	was := q.instances["1"]
	delete(q.instances, "1")
	hosts() // qui was never read: it could hold anything
	q.instances["1"] = []seedTorrent{{Hash: "z", Tracker: "https://tracker.beta.example/a", State: "uploading", Progress: 1}}
	hosts("tracker.beta.example")
	delete(q.instances, "1")
	hosts("tracker.beta.example", "tracker.gamma.example")
	q.instances["1"] = was
	hosts("tracker.alpha.example")
}

// Nor is another client the same as the main one because it is the same as the
// backup.
func TestTheSameAsABackupIsNotTheSameAsTheMainOne(t *testing.T) {
	d, q, qb := quiAndBackup(t)
	third := qbAt(qb.URL, qb.User, qb.Pass)
	third.ID = "third"
	setStored(t, d, withClient(third))
	qb.Set(func(s *qbittest.Server) { s.Torrents = []qbittest.Torrent{seeded("x", "gamma", "uploading", "")} })
	refreshQUI(d)
	delete(q.instances, "1")
	refreshQUI(d)
	if same := recallClients(d, d.Cfg.Settings())["third"].Same; same != "" {
		t.Errorf("same as %q", same)
	}
}

// Nor does the backup answer for one that was the same as the main one.
func TestABackupDoesNotCoverTheMainOnesTwin(t *testing.T) {
	d, q, qb := quiAndBackup(t)
	twin := qbittest.New(t)
	twin.Torrents = []qbittest.Torrent{seeded("a", "alpha", "uploading", ""), seeded("b", "alpha", "uploading", "")}
	second := qbAt(twin.URL, twin.User, twin.Pass)
	second.ID = "twin"
	setStored(t, d, withClient(second))
	wantSeedSizes(t, d, map[string]string{"t1": "2.00 GiB"})
	if same := recallClients(d, d.Cfg.Settings())["twin"].Same; same != "qui/1" {
		t.Fatalf("same as %q", same)
	}
	delete(q.instances, "1")
	twin.Close()
	qb.Set(func(s *qbittest.Server) { s.Torrents = []qbittest.Torrent{seeded("x", "gamma", "uploading", "")} })
	wantSeedSizes(t, d, map[string]string{"t1": "2.00 GiB", "t3": "1.00 GiB"})
}

// A client whose list can't be read has torrents where it reports problems, on
// a tracker it had none on before too.
func TestProblemsShowWhereAClientHasTorrents(t *testing.T) {
	qui := quiCutShort(t)
	qb := qbittest.New(t)
	qb.Torrents = []qbittest.Torrent{seeded("m", "alpha", "uploading", "")}
	d := needDeps(t, newTorrentQUI(t))
	client := quiAt(qui.URL, "")
	setStored(t, d, clientsAre(client, qbAt(qb.URL, qb.User, qb.Pass)))
	if err := d.DB.SetClientMemory(map[string]string{"qui/1": fmt.Sprintf(`{"of":%q,"hosts":["tracker.beta.example"]}`, clientKey(client))}); err != nil {
		t.Fatal(err)
	}
	if err := d.Stats.SaveQUI("t1", map[string]any{"seed_size": "5.00 GiB"}); err != nil {
		t.Fatal(err)
	}
	wantSeedSizes(t, d, map[string]string{"t1": "5.00 GiB"})
}

// Numbers that what is kept doesn't cover aren't stored.
func TestNothingIsStoredWhenWhatIsKeptCannotBe(t *testing.T) {
	q := newTorrentQUI(t)
	q.instances["1"] = []seedTorrent{{Hash: "a", Tracker: "https://tracker.alpha.example/a", State: "stalledUP", Progress: 1, Size: gib}}
	d := seedDeps(t, q, 1)
	works := d.DB
	broken, err := store.Open(filepath.Join(t.TempDir(), "broken.db"))
	if err != nil {
		t.Fatal(err)
	}
	broken.Close()
	d.DB = broken
	refreshQUI(d)
	d.DB = works
	if layer, _ := d.DB.Layer("t1", string(models.SourceQUI)); len(layer) != 0 {
		t.Errorf("stored %v", layer)
	}
	wantSeedSizes(t, d, map[string]string{"t1": "1.00 GiB"})
}

// A proxy answers for a qui that is down, in its own way.
func TestCustomizationsRefusedForAQUIThatIsDown(t *testing.T) {
	d, q, qb := quiAndBackup(t)
	q.customs = func(w http.ResponseWriter) {
		fmt.Fprint(w, `[{"domains":["tracker.alpha.example","alpha-mirror.example"]}]`)
	}
	wantSeedSizes(t, d, map[string]string{"t1": "2.00 GiB"})
	delete(q.instances, "1")
	q.customs = func(w http.ResponseWriter) { http.Error(w, "no such service", http.StatusNotFound) }
	addTo(qb, seeded("c", "alpha-mirror", "uploading", ""))
	wantSeedSizes(t, d, map[string]string{"t1": "3.00 GiB"})
	qb.Set(func(s *qbittest.Server) { s.Torrents = s.Torrents[2:] }) // only the mirror's
	wantSeedSizes(t, d, map[string]string{"t1": "1.00 GiB"})
	addTo(qb, seeded("a", "alpha", "uploading", ""), seeded("b", "alpha", "uploading", ""))

	// With another of its instances up, it is qui itself that refuses.
	q.instances["2"] = []seedTorrent{{Hash: "z", Tracker: "https://tracker.beta.example/a", State: "uploading", Progress: 1}}
	setStored(t, d, func(s *models.Settings) { s.TorrentClients[0].Instances = []int{2, 1} })
	wantSeedSizes(t, d, map[string]string{"t1": "2.00 GiB"})
}

// What is kept is saved before the numbers, so it is never older than they are:
// a pass whose numbers are dropped has saved it.
func TestWhatIsKeptIsSavedFirst(t *testing.T) {
	q := newTorrentQUI(t)
	q.instances["1"] = []seedTorrent{{Hash: "a", Tracker: "https://tracker.alpha.example/a", State: "stalledUP", Progress: 1, Size: gib}}
	d := seedDeps(t, q, 1)
	q.customs = func(w http.ResponseWriter) {
		setStored(t, d, func(s *models.Settings) { s.QUISeedTimeEstimate = !s.QUISeedTimeEstimate })
		fmt.Fprint(w, `[]`)
	}
	refreshQUI(d)
	if layer, _ := d.DB.Layer("t1", string(models.SourceQUI)); len(layer) != 0 {
		t.Fatalf("the pass wasn't dropped: %v", layer)
	}
	if got := recallClients(d, d.Cfg.Settings())["qui/1"].Hosts; !reflect.DeepEqual(got, []string{"tracker.alpha.example"}) {
		t.Errorf("kept %q", got)
	}
}

func TestClientKeyHasNoSecrets(t *testing.T) {
	c := models.TorrentClient{Kind: models.ClientQUI, URL: "http://alice:made-up@192.0.2.1:7476/qui?apikey=made-up#made-up"}
	if got, want := clientKey(c), "qui http://192.0.2.1:7476/qui"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestAnnounceHosts(t *testing.T) {
	got := announceHosts([]quiTorrent{
		{Tracker: "https://b.example/x"}, {Tracker: "https://a.example/y", State: "error"}, {Tracker: "https://b.example/z", Health: "unregistered"},
		{}, // no tracker at all: nobody's
	})
	if want := []string{"a.example", "b.example"}; !reflect.DeepEqual(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
	for _, t2 := range []quiTorrent{{TrackersCount: 1}, {State: "checkingResumeData"}} {
		if got := announceHosts([]quiTorrent{t2}); !reflect.DeepEqual(got, []string{""}) {
			t.Errorf("%+v: %q", t2, got)
		}
	}
}
