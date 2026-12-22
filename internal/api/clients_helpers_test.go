package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

// Torrent clients as they are stored. Each has its kind for an id, as those
// converted from the old settings do.

// quiAt is a qui at url. With no instances named it is instance 1.
func quiAt(url, key string, instances ...int) models.TorrentClient {
	if len(instances) == 0 {
		instances = []int{1}
	}
	return models.TorrentClient{ID: "qui", Kind: models.ClientQUI, Name: "qui", Enabled: true, Bar: true, URL: url, Password: key, Instances: instances}
}

func qbAt(url, user, pass string) models.TorrentClient {
	return models.TorrentClient{ID: "qbittorrent", Kind: models.ClientQBittorrent, Name: "qBittorrent", Enabled: true, Bar: true, URL: url, Username: user, Password: pass}
}

func delugeAt(url, pass string) models.TorrentClient {
	return models.TorrentClient{ID: "deluge", Kind: models.ClientDeluge, Name: "Deluge", Enabled: true, Bar: true, URL: url, Password: pass}
}

// clientsAre makes these the stored clients.
func clientsAre(clients ...models.TorrentClient) func(*models.Settings) {
	return func(s *models.Settings) { s.TorrentClients = clients }
}

// withClient adds one to the stored clients.
func withClient(c models.TorrentClient) func(*models.Settings) {
	return func(s *models.Settings) { s.TorrentClients = append(s.TorrentClients, c) }
}

// switchClients makes these the clients as a change on the page does, without
// having to connect to them: what the old ones reported is settled.
func switchClients(t *testing.T, d *Deps, clients ...models.TorrentClient) {
	t.Helper()
	before, after, err := d.Cfg.PatchSettings(func(s *models.Settings) error { s.TorrentClients = clients; return nil })
	if err != nil {
		t.Fatal(err)
	}
	settleTorrentStats(d, before, after)
}

func storedClient(t *testing.T, d *Deps, id string) models.TorrentClient {
	t.Helper()
	c, ok := clientByID(d.Cfg.Settings(), id)
	if !ok {
		t.Fatalf("no client %q in %+v", id, maskClients(d.Cfg.Settings().TorrentClients))
	}
	return c
}

// onlyClient is the one client there is.
func onlyClient(t *testing.T, d *Deps) models.TorrentClient {
	t.Helper()
	list := d.Cfg.Settings().TorrentClients
	if len(list) != 1 {
		t.Fatalf("%d clients, want 1", len(list))
	}
	return list[0]
}

// sendClient calls /api/clients+path and waits for what it settles.
func sendClient(t *testing.T, router http.Handler, method, path string, body map[string]any) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(body)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(method, "/api/clients"+path, strings.NewReader(string(b))))
	quiWork.Wait()
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if s := rec.Body.String(); strings.Contains(s, "stored-") || strings.Contains(s, "made-up") {
		t.Errorf("%s %s answered with a secret", method, path)
	}
	return rec.Code, out
}

// barOf is what the bar of a source asks for: a client, or "qui/1".
func barOf(t *testing.T, d *Deps, source string) map[string]any {
	t.Helper()
	id, instance, _ := strings.Cut(source, "/")
	rec := httptest.NewRecorder()
	NewRouter(d).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/clients/"+id+"/stats?instance="+instance, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}
