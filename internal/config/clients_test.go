package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

// openWith opens a config file that has these settings, and returns it with
// what the file then holds.
func openWith(t *testing.T, settings string) (*Manager, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"settings":`+settings+`}`), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return m, string(b)
}

// The settings from before the list carry over, read from a file and from an
// export alike, and are gone from the file after it.
func TestOldClientSettingsBecomeClients(t *testing.T) {
	qui := models.TorrentClient{ID: "qui", Kind: "qui", Name: "qui", Enabled: true, Bar: true, URL: "http://qui.invalid:7476", Password: "k", Instances: []int{1, 3}}
	with := func(c models.TorrentClient, change func(*models.TorrentClient)) models.TorrentClient {
		change(&c)
		return c
	}
	for _, tc := range []struct {
		name, settings string
		want           []models.TorrentClient
	}{
		{"none", `{}`, nil},
		{"the address that was filled in from the start", `{"qui_url":"http://localhost:7476","qui_api_key":"","qui_enabled_instances":[],"qui_bars_visible":null}`, nil},
		{"qui", `{"qui_url":"http://qui.invalid:7476/","qui_api_key":"k","qui_enabled_instances":[1,3]}`, []models.TorrentClient{qui}},
		{"qui with its bars off", `{"qui_url":"http://qui.invalid:7476","qui_api_key":"k","qui_enabled_instances":[1,3],"qui_bars_visible":false}`,
			[]models.TorrentClient{with(qui, func(c *models.TorrentClient) { c.Bar = false })}},
		{"qui without a key", `{"qui_url":"http://qui.invalid:7476","qui_enabled_instances":[1,3]}`,
			[]models.TorrentClient{with(qui, func(c *models.TorrentClient) { c.Password = "" })}},
		// Its first instance was read, and there was no bar.
		{"qui with no instance chosen", `{"qui_url":"http://qui.invalid:7476","qui_api_key":"k","qui_enabled_instances":[]}`,
			[]models.TorrentClient{with(qui, func(c *models.TorrentClient) { c.Instances, c.Bar = []int{1}, false })}},
		{"qui with neither, at an address of its own", `{"qui_url":"http://qui.invalid:7476"}`,
			[]models.TorrentClient{with(qui, func(c *models.TorrentClient) { c.Password, c.Instances, c.Bar = "", []int{1}, false })}},
		// A file from an older version put over one from this.
		{"both", `{"torrent_clients":[{"id":"qui","kind":"qui","name":"Home","enabled":true,"bar":true,"url":"http://qui.invalid:7476","password":"k","instances":[1,3]}],
			"qui_url":"http://old.invalid:7476","qui_api_key":"old","qui_enabled_instances":[2]}`,
			[]models.TorrentClient{with(qui, func(c *models.TorrentClient) { c.Name = "Home" })}},
		{"one of each", `{"qui_url":"http://qui.invalid:7476","qui_api_key":"k","qui_enabled_instances":[1,3],
			"qbittorrent_url":"http://qb.invalid","qbittorrent_username":"alice","qbittorrent_password":"p1","qbittorrent_bar_visible":false,
			"deluge_url":"http://dl.invalid","deluge_password":"p2"}`, []models.TorrentClient{qui,
			{ID: "qbittorrent", Kind: "qbittorrent", Name: "qBittorrent", Enabled: true, URL: "http://qb.invalid", Username: "alice", Password: "p1", Instances: []int{}},
			{ID: "deluge", Kind: "deluge", Name: "Deluge", Enabled: true, Bar: true, URL: "http://dl.invalid", Password: "p2", Instances: []int{}}}},
	} {
		if tc.want == nil {
			tc.want = []models.TorrentClient{}
		}
		opened, file := openWith(t, tc.settings)
		imported := openTemp(t)
		if err := imported.Import([]byte(`{"settings":`+tc.settings+`}`), nil); err != nil {
			t.Fatal(err)
		}
		for how, m := range map[string]*Manager{"opened": opened, "imported": imported} {
			s := m.Settings()
			if !reflect.DeepEqual(s.TorrentClients, tc.want) || !reflect.DeepEqual(s.OldClientSettings, models.OldClientSettings{}) {
				t.Errorf("%s, %s:\ngot  %+v and %+v\nwant %+v", tc.name, how, s.TorrentClients, s.OldClientSettings, tc.want)
			}
		}
		if len(tc.want) > 0 && strings.Contains(file, "qui_url") {
			t.Errorf("%s: the file still has the old settings", tc.name)
		}
		// And again changes nothing.
		again := openTemp(t)
		b, _ := json.Marshal(map[string]any{"settings": opened.Settings()})
		if err := again.Import(b, nil); err != nil {
			t.Fatal(err)
		}
		if got := again.Settings().TorrentClients; !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s, exported and imported: %+v", tc.name, got)
		}
	}
}

// Whatever a file edited by hand holds, the list can be relied on.
func TestClientsAreTidied(t *testing.T) {
	m, _ := openWith(t, `{"torrent_clients":[
		{"id":"a","kind":"deluge","name":"  Music  ","url":"http://dl.invalid","instances":[4]},
		{"id":"a","kind":"qbittorrent","url":"http://qb.invalid"},
		{"id":"../x\"","kind":"qui","name":"`+strings.Repeat("é", 50)+`","url":"http://qui.invalid"},
		{"id":"b","kind":"rtorrent","url":"http://rt.invalid"},
		{"id":"c","kind":"qui","url":" "}
	]}`)
	got := m.Settings().TorrentClients
	if len(got) != 3 {
		t.Fatalf("%d kept, want 3: %+v", len(got), got)
	}
	ids := map[string]bool{}
	for _, c := range got {
		if !clientID.MatchString(c.ID) || ids[c.ID] {
			t.Errorf("id %q", c.ID)
		}
		ids[c.ID] = true
		if len(c.Instances) != 0 || c.Instances == nil {
			t.Errorf("%s: instances %v", c.Name, c.Instances)
		}
	}
	if got[0].ID != "a" || got[0].Name != "Music" || got[1].Name != "qBittorrent" || got[2].Name != strings.Repeat("é", maxClientName) {
		t.Errorf("%+v", got)
	}
}

func TestCanBackUp(t *testing.T) {
	list := func(change func([]models.TorrentClient)) []models.TorrentClient {
		out := []models.TorrentClient{
			{ID: "q", Kind: models.ClientQUI, Instances: []int{1}}, {ID: "a", Kind: models.ClientQBittorrent},
			{ID: "b", Kind: models.ClientQBittorrent}, {ID: "d", Kind: models.ClientDeluge}, {ID: "e", Kind: models.ClientDeluge},
		}
		if change != nil {
			change(out)
		}
		return out
	}
	plain := list(nil)
	for _, tc := range []struct {
		clients []models.TorrentClient
		client  int
		source  string
		want    bool
	}{
		{plain, 1, "q/1", true},
		{plain, 1, "q/2", true}, // one that isn't chosen just now
		{plain, 1, "b", true},
		{plain, 3, "e", true},
		{plain, 1, "a", false},   // itself
		{plain, 1, "q", false},   // which of its instances?
		{plain, 1, "q/0", false}, // no such number
		{plain, 1, "q/01", false},
		{plain, 1, "q/x", false},
		{plain, 1, "b/1", false}, // not a qui
		{plain, 1, "d", false},   // other software
		{plain, 3, "q/1", false},
		{plain, 0, "a", false}, // a qui stands in for nobody
		{plain, 1, "gone", false},
		{plain, 1, "", false},
		{list(func(l []models.TorrentClient) { l[1].BackupFor = "q/1" }), 1, "q/1", true},  // what it has
		{list(func(l []models.TorrentClient) { l[2].BackupFor = "q/1" }), 1, "q/1", false}, // taken
		{list(func(l []models.TorrentClient) { l[2].BackupFor = "q/1" }), 1, "b", false},   // a backup itself
		{list(func(l []models.TorrentClient) { l[2].BackupFor = "a" }), 1, "q/1", false},   // has one itself
	} {
		if got := CanBackUp(tc.clients, tc.clients[tc.client], tc.source); got != tc.want {
			t.Errorf("%s for %q: %v, want %v", tc.clients[tc.client].ID, tc.source, got, tc.want)
		}
	}

	// A file can hold what the page can't choose. What is wrong is dropped.
	m, _ := openWith(t, `{"torrent_clients":[
		{"id":"q","kind":"qui","url":"http://qui.invalid","instances":[1],"backup_for":"a"},
		{"id":"a","kind":"qbittorrent","url":"http://a.invalid","backup_for":"b"},
		{"id":"b","kind":"qbittorrent","url":"http://b.invalid","backup_for":"a"},
		{"id":"c","kind":"qbittorrent","url":"http://c.invalid","backup_for":"q/1"},
		{"id":"d","kind":"deluge","url":"http://d.invalid","backup_for":"gone"}
	]}`)
	got := map[string]string{}
	for _, c := range m.Settings().TorrentClients {
		got[c.ID] = c.BackupFor
	}
	if want := map[string]string{"q": "", "a": "", "b": "a", "c": "q/1", "d": ""}; !reflect.DeepEqual(got, want) {
		t.Errorf("kept %v, want %v", got, want)
	}
}
