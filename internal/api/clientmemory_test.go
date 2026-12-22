package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/Yata-Dash/Yata-Dash/internal/deluge/delugetest"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/qbittorrent/qbittest"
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
			map[string]string{"qbittorrent": fmt.Sprintf(`{"of":%q,"same":"qui/1"}`, clientKey(direct))}, "1"},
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
