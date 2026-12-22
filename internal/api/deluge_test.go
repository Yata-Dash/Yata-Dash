package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/Yata-Dash/Yata-Dash/internal/deluge/delugetest"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/qbittorrent/qbittest"
)

// inDeluge is a torrent of qbittest's as Deluge would have it.
func inDeluge(t qbittest.Torrent) delugetest.Torrent {
	state, status := map[string]string{"uploading": "Seeding", "stalledUP": "Seeding", "stoppedUP": "Paused",
		"queuedUP": "Queued", "missingFiles": "Error", "metaDL": "Downloading"}[t["state"].(string)], "Announce OK"
	out := delugetest.Torrent{"hash": t["hash"], "name": t["name"], "state": state, "is_finished": t["progress"] == 1,
		"total_wanted": t["size"], "total_size": t["total_size"], "all_time_download": t["downloaded"], "ratio": t["ratio"],
		"seeding_time": t["seeding_time"], "time_added": t["added_on"], "private": true,
		"tracker": t["tracker"], "trackers": []any{map[string]any{"url": t["tracker"]}}}
	if trackers, _ := t["trackers"].([]any); len(trackers) > 0 {
		if msg := trackers[0].(map[string]any)["msg"]; msg != "" {
			status = fmt.Sprint("Error: ", msg)
		}
	}
	out["tracker_status"] = status
	if t["state"] == "metaDL" {
		out["total_wanted"], out["total_size"] = 0, 0
	}
	return out
}

func newDeluge(t *testing.T, torrents ...qbittest.Torrent) *delugetest.Server {
	t.Helper()
	s := delugetest.New(t)
	for _, tor := range torrents {
		s.Torrents = append(s.Torrents, inDeluge(tor))
	}
	return s
}

// delugeDeps is directDeps with a Deluge instead of the qBittorrent.
func delugeDeps(t *testing.T, s *delugetest.Server) *Deps {
	t.Helper()
	d := directDeps(t, qbittest.New(t))
	setStored(t, d, func(set *models.Settings) {
		set.QBittorrentURL, set.QBittorrentUsername, set.QBittorrentPassword = "", "", ""
		set.DelugeURL, set.DelugePassword = s.URL, s.Pass
	})
	return d
}

// The same torrents count the same, whichever client has them.
func TestDelugeGivesWhatQBittorrentDoes(t *testing.T) {
	d := delugeDeps(t, newDeluge(t, manyTorrents()...))
	average := (5*10 + 2) * daySeconds / 8
	wantLayer(t, d, "t1", counts(1, 1, 0, 1, "seed_size", "4.00 GiB", "avg_seed_time", fmt.Sprint(average),
		"qui_seed_needed", "2", "qui_seed_stopped", "1"))
	wantLayer(t, d, "t2", counts(0, 0, 1, 0, "seed_size", "1.00 GiB", "avg_seed_time", fmt.Sprint(10*daySeconds)))
	wantLayer(t, d, "t3", counts(0, 0, 0, 0))
}

// Deluge seeds five at once unless told otherwise, and queues the rest. Those
// aren't announced, so no tracker counts them.
func TestDelugesQueue(t *testing.T) {
	d := delugeDeps(t, newDeluge(t, seeded("a", "alpha", "uploading", ""),
		but(seeded("b", "alpha", "queuedUP", ""), "seeding_time", daySeconds)))
	wantLayer(t, d, "t1", counts(0, 0, 0, 0, "seed_size", "1.00 GiB", "avg_seed_time", fmt.Sprint(11*daySeconds/2),
		"qui_seed_needed", "1", "qui_seed_stopped", "1"))
}

// Whether it is finished isn't known while it is checked, so nothing drops.
func TestDelugeCheckingATorrent(t *testing.T) {
	s := newDeluge(t, seeded("a", "alpha", "uploading", ""), but(seeded("b", "alpha", "uploading", ""), "seeding_time", daySeconds))
	d := delugeDeps(t, s)
	refreshQUI(d)
	s.Set(func(s *delugetest.Server) {
		s.Torrents[1]["state"], s.Torrents[1]["is_finished"], s.Torrents[1]["progress"] = "Checking", false, 12.5
	})
	wantLayer(t, d, "t1", counts(0, 0, 0, 0, "seed_size", "2.00 GiB", "avg_seed_time", fmt.Sprint(10*daySeconds),
		"qui_seed_needed", "1", "qui_seed_stopped", "0"))
}

func TestDelugeBesideQBittorrent(t *testing.T) {
	qb, dl := qbittest.New(t), newDeluge(t, manyTorrents()[4], seeded("z", "alpha", "uploading", ""))
	qb.Torrents = manyTorrents()[:5]
	d := directDeps(t, qb)
	setStored(t, d, func(s *models.Settings) { s.DelugeURL, s.DelugePassword = dl.URL, dl.Pass })
	want := counts(2, 0, 0, 0, "seed_size", "4.00 GiB", "avg_seed_time", fmt.Sprint((5*10+2)*daySeconds/7),
		"qui_seed_needed", "2", "qui_seed_stopped", "1")
	wantLayer(t, d, "t1", want)
	// Without its daemon, what they add up to is unknown, so it stands.
	dl.Set(func(s *delugetest.Server) { s.Attached, s.Offline = false, true })
	wantLayer(t, d, "t1", want)
}

func TestDelugeBar(t *testing.T) {
	s := newDeluge(t, manyTorrents()...)
	s.Stats["upload_rate"], s.Stats["free_space"] = 1500.0, 7*gib
	d := delugeDeps(t, s)
	refreshQUI(d)
	want := map[string]any{"connection_status": "connected", "dl_info_speed": 0.0, "up_info_speed": 1500.0, "dl_rate_limit": 0.0,
		"up_rate_limit": 0.0, "use_alt_speed_limits": false, "free_space_on_disk": float64(7 * gib), "global_ratio": "",
		"seeding": 7.0, "downloading": 1.0, "paused": 1.0, "errors": 1.0, "checking": 0.0, "queued": 0.0, "total_torrents": 10.0,
		"total_size": float64(9 * gib), "unregistered": 2.0, "need_seeding": bar(2, 1, map[string]any{"name": "alpha", "total": 2.0, "stopped": 1.0})}
	if got := barOf(t, d, "deluge"); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
	if e := directBar(t, d)["error"]; e != "not_connected" {
		t.Errorf("qBittorrent's bar: %v, want not_connected", e)
	}
	s.Set(func(s *delugetest.Server) { s.Attached, s.Offline = false, true })
	d.direct = directHolder{} // past the moment an answer serves for
	if e := barOf(t, d, "deluge")["error"]; e != "daemon_offline" {
		t.Errorf("without a daemon: %v", e)
	}
}

func TestConnectingDeluge(t *testing.T) {
	s := newDeluge(t, manyTorrents()[:3]...)
	d := needDeps(t, newTorrentQUI(t))
	setStored(t, d, func(s *models.Settings) { s.QUIURL, s.QUIEnabledInstances = "", nil })
	router := NewRouter(d)
	connect := func(url, pass string) (int, map[string]any) {
		t.Helper()
		// A username means nothing to it.
		code, body := postIntegration(t, router, "/api/deluge/connect", map[string]string{"url": url, "username": "alice", "password": pass})
		quiWork.Wait()
		return code, body
	}
	code, body := connect(s.URL, "wrong")
	if set := d.Cfg.Settings(); code != http.StatusBadGateway || body["error"] != "login_refused" || set.DelugeURL != "" || set.DelugePassword != "" {
		t.Errorf("wrong password: %d %v, stored %q", code, body, set.DelugeURL)
	}
	if code, body = connect(s.URL+"/", s.Pass); code != http.StatusOK || body["version"] != "2.2.0" {
		t.Fatalf("%d %v", code, body)
	}
	if set := d.Cfg.Settings(); set.DelugeURL != s.URL || set.DelugePassword != s.Pass || set.QBittorrentURL != "" {
		t.Errorf("stored %q, and for qBittorrent %q", set.DelugeURL, set.QBittorrentURL)
	}
	if got := quiLayer(t, d)["seed_size"]; got != "3.00 GiB" {
		t.Errorf("seed_size = %v, want 3.00 GiB without waiting for a refresh", got)
	}
	if n := s.Called("auth.login"); n != 2 {
		t.Errorf("%d logins, want 2: the one refused, and one kept in use", n)
	}
	if code, body := connect(s.URL, maskedKey); code != http.StatusOK || d.Cfg.Settings().DelugePassword != s.Pass {
		t.Errorf("again, with the mask: %d %v", code, body)
	}
	other := httptest.NewServer(http.NotFoundHandler())
	defer other.Close()
	if code, body := connect(other.URL, maskedKey); code != http.StatusBadRequest || body["error"] != "password_needed" {
		t.Errorf("elsewhere, with the mask: %d %v, want password_needed", code, body)
	}
	if rec := patchSettingsRaw(t, router, http.MethodPatch, `{"deluge_url":""}`); rec.Code != http.StatusOK {
		t.Fatal(rec.Code)
	}
	quiWork.Wait()
	if set := d.Cfg.Settings(); set.DelugePassword != "" || len(quiLayer(t, d)) != 0 {
		t.Errorf("left behind after disconnecting: password kept %v, %v", set.DelugePassword != "", quiLayer(t, d))
	}
}
