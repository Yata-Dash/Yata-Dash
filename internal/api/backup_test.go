package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/Yata-Dash/Yata-Dash/internal/config"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/qbittorrent/qbittest"
	"github.com/Yata-Dash/Yata-Dash/internal/store"
)

// A torrent client that is the backup for another (models.TorrentClient.BackupFor).

func backupFor(c models.TorrentClient, source string) models.TorrentClient {
	c.BackupFor = source
	return c
}

// asQUIHas is what qui says of torrents in a qBittorrent it manages.
func asQUIHas(torrents []qbittest.Torrent) (out []seedTorrent) {
	for _, t := range torrents {
		out = append(out, seedTorrent{Hash: t["hash"].(string), Added: 1_700_000_000, Tracker: t["tracker"].(string), State: t["state"].(string), Progress: 1, Size: gib})
	}
	return out
}

// quiAndBackup is a qui whose instance 1 is qb, which is its backup.
func quiAndBackup(t *testing.T) (*Deps, *torrentQUI, *qbittest.Server) {
	t.Helper()
	q, qb := newTorrentQUI(t), qbittest.New(t)
	qb.Torrents = []qbittest.Torrent{seeded("a", "alpha", "uploading", ""), seeded("b", "alpha", "uploading", "")}
	q.instances["1"] = asQUIHas(qb.Torrents)
	d := directDeps(t, qb)
	setStored(t, d, clientsAre(quiAt(q.URL, "", 1), backupFor(qbAt(qb.URL, qb.User, qb.Pass), "qui/1")))
	return d, q, qb
}

func TestABackupIsReadOnlyWhileTheOtherIsNot(t *testing.T) {
	d, q, qb := quiAndBackup(t)
	q.customs = func(w http.ResponseWriter) {
		fmt.Fprint(w, `[{"domains":["tracker.alpha.example","alpha-mirror.example"]}]`)
	}
	wantSeedSizes(t, d, map[string]string{"t1": "2.00 GiB"})
	if n := len(qb.Requests()); n != 0 {
		t.Errorf("asked %d times while qui answers", n)
	}

	// qui is gone, and with it what it says of mirror domains. What the backup
	// holds by now counts, the lost torrent too.
	was := q.instances["1"]
	delete(q.instances, "1")
	q.customs = func(w http.ResponseWriter) { http.Error(w, "down", http.StatusBadGateway) }
	qb.Set(func(s *qbittest.Server) {
		s.Torrents = append(s.Torrents, seeded("c", "alpha-mirror", "uploading", ""), seeded("e", "alpha", "uploading", "Unregistered torrent"))
	})
	wantSeedSizes(t, d, map[string]string{"t1": "3.00 GiB"})
	if n := storedCount(t, d, "qui_unregistered"); n != "1" {
		t.Errorf("unregistered = %s, want 1", n)
	}
	if bar := barOf(t, d, "qbittorrent"); bar["unregistered"] != float64(1) || bar["need_seeding"] == nil {
		t.Errorf("its bar: %v", bar)
	}

	// Neither answers: what was there stands.
	qb.Set(func(s *qbittest.Server) { s.Torrents = nil })
	qb.Close()
	wantSeedSizes(t, d, map[string]string{"t1": "3.00 GiB"})

	q.instances["1"] = was
	wantSeedSizes(t, d, map[string]string{"t1": "2.00 GiB"})
	if n, ok := d.quiNeeds.get("qbittorrent"); ok {
		t.Errorf("its bar would begin with %+v the next time", n)
	}
}

// It is as good as missing when qui answers but can't list the torrents.
func TestABackupForTorrentsThatCannotBeRead(t *testing.T) {
	d, q, _ := quiAndBackup(t)
	for i := range quiPageSize {
		q.instances["1"] = append(q.instances["1"], seedTorrent{Hash: fmt.Sprint("more", i), Tracker: "https://tracker.beta.example/announce", State: "uploading", Progress: 1, Size: gib})
	}
	q.failPage = "1"
	wantSeedSizes(t, d, map[string]string{"t1": "2.00 GiB", "t2": ""})
}

// It covers the one it is for. Another that is down can still hold anything.
func TestABackupCoversOnlyItsOwn(t *testing.T) {
	d, q, qb := quiAndBackup(t)
	q.instances["2"] = []seedTorrent{{Hash: "z", Tracker: "https://tracker.alpha.example/announce", State: "uploading", Progress: 1, Size: 4 * gib}}
	setStored(t, d, func(s *models.Settings) { s.TorrentClients[0].Instances = []int{1, 2} })
	wantSeedSizes(t, d, map[string]string{"t1": "6.00 GiB"})
	delete(q.instances, "2")
	wantSeedSizes(t, d, map[string]string{"t1": "6.00 GiB"})
	if n := len(qb.Requests()); n != 0 {
		t.Errorf("read for the wrong one: %d requests", n)
	}
	delete(q.instances, "1")
	q.instances["2"] = []seedTorrent{{Hash: "z", Tracker: "https://tracker.alpha.example/announce", State: "uploading", Progress: 1, Size: 8 * gib}}
	wantSeedSizes(t, d, map[string]string{"t1": "10.00 GiB"})
}

// Without the one it is for, because that is switched off or not chosen in its
// qui, a backup is a client like any other.
func TestABackupForOneThatIsOff(t *testing.T) {
	for name, change := range map[string]func(*models.Settings){
		"off":        func(s *models.Settings) { s.TorrentClients[0].Enabled = false },
		"not chosen": func(s *models.Settings) { s.TorrentClients[0].Instances = []int{2} },
	} {
		d, q, _ := quiAndBackup(t)
		q.instances["2"] = nil
		setStored(t, d, change)
		wantSeedSizes(t, d, map[string]string{"t1": "2.00 GiB"})
		if got := clientStates(d, d.Cfg.Settings()); got[len(got)-1].id != "qbittorrent" {
			t.Errorf("%s: it isn't watched: %+v", name, got)
		}
	}
	d, _, qb := quiAndBackup(t)
	setStored(t, d, func(s *models.Settings) { s.TorrentClients[1].Enabled = false })
	wantSeedSizes(t, d, map[string]string{"t1": "2.00 GiB"})
	if n := len(qb.Requests()); n != 0 {
		t.Errorf("a backup that is off was asked %d times", n)
	}
}

func TestChoosingABackup(t *testing.T) {
	d, _, qb := quiAndBackup(t)
	router := NewRouter(d)
	setStored(t, d, func(s *models.Settings) { s.TorrentClients[1].BackupFor = "" })
	refreshQUI(d)
	patch := func(id, source string) int {
		t.Helper()
		code, _ := sendClient(t, router, http.MethodPatch, "/"+id, map[string]any{"backup_for": source})
		return code
	}
	if code := patch("qbittorrent", "qui/1"); code != http.StatusOK || storedClient(t, d, "qbittorrent").BackupFor != "qui/1" {
		t.Fatalf("status %d, stored %q", code, storedClient(t, d, "qbittorrent").BackupFor)
	}
	asked := len(qb.Requests())
	wantSeedSizes(t, d, map[string]string{"t1": "2.00 GiB"})
	if n := len(qb.Requests()); n != asked {
		t.Errorf("still read: %d more requests", n-asked)
	}
	for id, source := range map[string]string{"qbittorrent": "gone", "qui": "qbittorrent"} {
		if code := patch(id, source); code != http.StatusBadRequest {
			t.Errorf("%s for %s: status %d, want 400", id, source, code)
		}
	}
	if got := storedClient(t, d, "qbittorrent").BackupFor; got != "qui/1" {
		t.Errorf("a refused one was saved: %q", got)
	}
	if code := patch("qbittorrent", ""); code != http.StatusOK || storedClient(t, d, "qbittorrent").BackupFor != "" {
		t.Errorf("not a backup any more: status %d", code)
	}
	// Deleting the one it is for leaves a client like any other.
	patch("qbittorrent", "qui/1")
	_, out := sendClient(t, router, http.MethodDelete, "/qui", nil)
	if got := onlyClient(t, d); got.BackupFor != "" || !got.Enabled || out["torrent_clients"].([]any)[0].(map[string]any)["backup_for"] != nil {
		t.Errorf("after deleting qui: %+v", got)
	}
	wantSeedSizes(t, d, map[string]string{"t1": "2.00 GiB"})
}

// What the page offers after connecting: which of the others it turned out to be.
func TestWhichClientItIsTheSameAs(t *testing.T) {
	d, q, qb := quiAndBackup(t)
	same := func(id string) string {
		t.Helper()
		rec := httptest.NewRecorder()
		NewRouter(d).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/clients/"+id+"/same", nil))
		return fmt.Sprint(rec.Code, " ", rec.Body.String())
	}
	want := func(id, w string) {
		t.Helper()
		if got := same(id); got != w {
			t.Errorf("%s: %q, want %q", id, got, w)
		}
	}
	q.instances["2"] = []seedTorrent{{Hash: "z"}}
	second := qbAt(qb.URL, qb.User, qb.Pass)
	second.ID = "second"
	setStored(t, d, clientsAre(quiAt(q.URL, "", 2, 1), qbAt(qb.URL, qb.User, qb.Pass)))
	want("qbittorrent", "200 {\"same_as\":\"qui/1\"}\n")
	want("qui", "200 {\"same_as\":\"\"}\n")
	want("gone", "404 {\"error\":\"not_found\"}\n")
	setStored(t, d, clientsAre(qbAt(qb.URL, qb.User, qb.Pass), second))
	want("second", "200 {\"same_as\":\"qbittorrent\"}\n")
	// Nor one that is switched off, or a backup already.
	setStored(t, d, func(s *models.Settings) { s.TorrentClients[0].Enabled = false })
	want("second", "200 {\"same_as\":\"\"}\n")
	asked := len(qb.Requests())
	want("qbittorrent", "200 {\"same_as\":\"\"}\n")
	if n := len(qb.Requests()); n != asked {
		t.Error("one that is switched off was asked")
	}
	// Two empty clients aren't the same.
	setStored(t, d, clientsAre(qbAt(qb.URL, qb.User, qb.Pass), second))
	qb.Set(func(s *qbittest.Server) { s.Torrents = nil })
	want("second", "200 {\"same_as\":\"\"}\n")
}

// ── The notice ──────────────────────────────────────────────────────────────

// noticeBodies are the texts of the notices, newest first.
func noticeBodies(t *testing.T, d *Deps) (out []string) {
	t.Helper()
	rows, _, err := d.DB.Alerts(store.AlertQuery{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range rows {
		out = append(out, a.Body)
	}
	return out
}

func TestClientDownSaysWhatIsReadInItsPlace(t *testing.T) {
	d := testDeps(t)
	answer := quiWith(t, d)
	one, two := qbittest.New(t), qbittest.New(t)
	home, vps := backupFor(qbAt(one.URL, one.User, one.Pass), "qui/1"), backupFor(qbAt(two.URL, two.User, two.Pass), "qui/2")
	home.ID, home.Name, vps.ID, vps.Name = "home", "Home", "vps", "VPS"
	setStored(t, d, func(s *models.Settings) { s.TorrentClients = append(s.TorrentClients, home, vps) })
	const (
		fine = `[{"id":1,"name":"Alice","connected":true},{"id":2,"name":"Bob","connected":true}]`
		bob  = `[{"id":1,"name":"Alice","connected":true},{"id":2,"name":"Bob","connected":false}]`
	)
	pass := one.Pass // the same for both
	refused := func(s *qbittest.Server, on bool) {
		s.Set(func(s *qbittest.Server) {
			if s.Pass = pass; on {
				s.Pass = "changed"
			}
		})
		s.Restart()
		d.direct = directHolder{} // it remembers a refusal
	}
	step := func(when, says string, want ...string) {
		t.Helper()
		watchClients(d)
		watchClients(d)
		wantNotices(t, d, when, want...)
		if b := noticeBodies(t, d); says != "" && b[0] != says {
			t.Errorf("%s: %q, want %q", when, b[0], says)
		}
	}
	*answer = fine
	step("all fine", "")
	if n := len(one.Requests()) + len(two.Requests()); n != 0 {
		t.Errorf("backups were asked %d times", n)
	}
	*answer = bob
	step("one instance down", "qui can\u2019t connect to it. Is qBittorrent running? Yata reads VPS in its place.", "Bob (in qui) is down*")
	*answer = fine
	step("back", "", "Bob (in qui) is down", "Bob (in qui) is back*")

	// qui itself: one notice for it and both instances. A backup that fails is
	// in there, and has none of its own.
	refused(two, true)
	*answer = "500"
	all := []string{"Bob (in qui) is down", "Bob (in qui) is back*", "Yata can\u2019t read qui*"}
	step("qui down", "Its answer isn\u2019t one Yata can use (http_500). Yata reads Home in its place. VPS can\u2019t be read in its place either.", all...)
	step("still down", "", all...)
	// While they are needed, backups are watched like any other.
	refused(two, false)
	all = append(all, "VPS is back*")
	step("one backup back", "", all...)
	refused(one, true)
	all = append(all, "Yata can\u2019t read Home*")
	step("the other gone", "", all...)
	// With qui back they aren't needed, or watched.
	*answer = fine
	all[2] = "Yata can\u2019t read qui"
	all = append(all, "qui is back*")
	step("qui back", "", all...)
	if down := d.Cfg.Notifications().ClientDown.Down; len(down) != 0 {
		t.Errorf("still down: %v", down)
	}
}

// Changing what a backup is for is settled like any other change to the clients.
func TestChangingABackupIsAChange(t *testing.T) {
	a := models.Settings{TorrentClients: []models.TorrentClient{quiAt("http://qui.invalid", "", 1), qbAt("http://qb.invalid", "", "")}}
	b := models.Settings{TorrentClients: []models.TorrentClient{a.TorrentClients[0], backupFor(a.TorrentClients[1], "qui/1")}}
	if reflect.DeepEqual(quiConfOf(a), quiConfOf(b)) {
		t.Error("they read as the same")
	}
	if !config.CanBackUp(b.TorrentClients, b.TorrentClients[1], "qui/1") {
		t.Error("the choice it already has is refused")
	}
}
