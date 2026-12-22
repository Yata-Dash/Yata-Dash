package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

// A stored credential only travels to the stored origin, for Test url
// overrides, tracker saves and settings saves. Every credential is invented.

// secretSink records each request's URL, headers and body.
type secretSink struct {
	srv  *httptest.Server
	mu   sync.Mutex
	seen strings.Builder
	hits int
}

func newSecretSink(t *testing.T) *secretSink {
	t.Helper()
	s := &secretSink{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.hits++
		s.seen.WriteString(r.URL.String() + "\n")
		for k, vs := range r.Header {
			s.seen.WriteString(k + ": " + strings.Join(vs, ",") + "\n")
		}
		s.seen.Write(body)
		s.mu.Unlock()
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *secretSink) received(secret string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Contains(s.seen.String(), secret)
}

const (
	storedTrackerKey    = "stored-tracker-key-invented"
	storedTrackerCookie = "stored-tracker-cookie-invented"
)

// addSecretTracker saves a tracker with a stored key and cookie, scraping allowed.
func addSecretTracker(t *testing.T, d *Deps, id, url string) {
	t.Helper()
	if err := d.Cfg.AddTracker(models.Tracker{
		ID: id, Name: "Secret " + id, URL: url, Type: "unit3d", Username: "someone",
		APIKey: storedTrackerKey, SessionCookie: storedTrackerCookie, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestTrackerTestWillNotSendStoredSecretsToAnotherHost(t *testing.T) {
	for name, body := range map[string]string{
		"masked": `{"url":%q,"api_key":"` + maskedKey + `","session_cookie":"` + maskedKey + `"}`,
		"absent": `{"url":%q}`,
	} {
		t.Run(name, func(t *testing.T) {
			d := testDeps(t)
			attacker := newSecretSink(t)
			addSecretTracker(t, d, "tleak1", "http://tracker.invalid")
			router := NewRouter(d)

			rec := postJSON(t, router, "/api/trackers/tleak1/test", fmt.Sprintf(body, attacker.srv.URL))
			if rec.Code != http.StatusOK {
				t.Fatalf("test: %d %s", rec.Code, rec.Body.String())
			}
			if attacker.received(storedTrackerKey) {
				t.Error("the stored API key was sent to the override host")
			}
			if attacker.received(storedTrackerCookie) {
				t.Error("the stored session cookie was sent to the override host")
			}
			var res TrackerTestResult
			_ = json.Unmarshal(rec.Body.Bytes(), &res)
			if res.API.Status != "not_configured" || res.API.Detail != "no_key" {
				t.Errorf("api = %+v, want not_configured/no_key — a new host needs its own key", res.API)
			}
		})
	}
}

// A supplied key reaches the other host; the masked stored cookie doesn't.
func TestTrackerTestUsesAnExplicitKeyForAnotherHost(t *testing.T) {
	d := testDeps(t)
	other := newSecretSink(t)
	addSecretTracker(t, d, "tleak2", "http://tracker.invalid")
	router := NewRouter(d)

	body := fmt.Sprintf(`{"url":%q,"api_key":"caller-supplied-key","session_cookie":%q}`, other.srv.URL, maskedKey)
	if rec := postJSON(t, router, "/api/trackers/tleak2/test", body); rec.Code != http.StatusOK {
		t.Fatalf("test: %d %s", rec.Code, rec.Body.String())
	}
	if !other.received("caller-supplied-key") {
		t.Error("the caller's own key was not used")
	}
	if other.received(storedTrackerKey) || other.received(storedTrackerCookie) {
		t.Error("a stored secret reached the other host alongside the caller's key")
	}
}

func TestTrackerTestKeepsStoredSecretsOnTheSameOrigin(t *testing.T) {
	d := testDeps(t)
	own := newSecretSink(t)
	addSecretTracker(t, d, "tleak3", own.srv.URL)
	router := NewRouter(d)

	body := fmt.Sprintf(`{"url":%q,"api_key":%q}`, own.srv.URL+"/", maskedKey)
	if rec := postJSON(t, router, "/api/trackers/tleak3/test", body); rec.Code != http.StatusOK {
		t.Fatalf("test: %d %s", rec.Code, rec.Body.String())
	}
	if !own.received(storedTrackerKey) {
		t.Error("the stored key was not used for its own origin")
	}
}

func putTracker(t *testing.T, router http.Handler, id, body string) models.TrackerView {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, "/api/trackers/"+id, strings.NewReader(body))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("save: %d %s", rec.Code, rec.Body.String())
	}
	var v models.TrackerView
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// The reply reflects the cleared secrets, which the edit panel relies on.
func TestTrackerSaveClearsSecretsWhenTheOriginChanges(t *testing.T) {
	d := testDeps(t)
	addSecretTracker(t, d, "tmove1", "http://tracker.invalid")
	router := NewRouter(d)

	v := putTracker(t, router, "tmove1",
		fmt.Sprintf(`{"url":"http://elsewhere.invalid","api_key":%q,"session_cookie":%q}`, maskedKey, maskedKey))

	got := mustTracker(t, d, "tmove1")
	if got.URL != "http://elsewhere.invalid" {
		t.Fatalf("url not saved: %q", got.URL)
	}
	if got.APIKey != "" || got.SessionCookie != "" {
		t.Errorf("secrets survived the move: key=%q cookie=%q", got.APIKey, got.SessionCookie)
	}
	if v.HasKey || v.HasSession || v.APIKeyMasked != "" {
		t.Errorf("reply still shows stored secrets: has_key=%v has_session=%v", v.HasKey, v.HasSession)
	}
}

func TestTrackerSaveKeepsSecretsOnTheSameOrigin(t *testing.T) {
	d := testDeps(t)
	addSecretTracker(t, d, "tmove2", "http://tracker.invalid")
	router := NewRouter(d)

	putTracker(t, router, "tmove2",
		fmt.Sprintf(`{"url":"HTTP://tracker.invalid:80/sub/","api_key":%q,"session_cookie":%q}`, maskedKey, maskedKey))

	got := mustTracker(t, d, "tmove2")
	if got.APIKey != storedTrackerKey || got.SessionCookie != storedTrackerCookie {
		t.Errorf("a same-origin edit lost the secrets: key=%q cookie=%q", got.APIKey, got.SessionCookie)
	}
}

// A typed secret is kept; the masked one is not carried over.
func TestTrackerSaveTakesAFreshSecretWithTheMove(t *testing.T) {
	d := testDeps(t)
	addSecretTracker(t, d, "tmove3", "http://tracker.invalid")
	router := NewRouter(d)

	putTracker(t, router, "tmove3",
		fmt.Sprintf(`{"url":"https://elsewhere.invalid","api_key":"new-host-key","session_cookie":%q}`, maskedKey))

	got := mustTracker(t, d, "tmove3")
	if got.APIKey != "new-host-key" {
		t.Errorf("api key = %q, want the one sent with the move", got.APIKey)
	}
	if got.SessionCookie != "" {
		t.Errorf("the masked cookie followed the tracker to a new host: %q", got.SessionCookie)
	}
}

func TestTrackerCreateKeepsItsCredentials(t *testing.T) {
	d := testDeps(t)
	router := NewRouter(d)

	rec := postJSON(t, router, "/api/trackers",
		`{"url":"https://new.invalid/","name":"New","type":"unit3d","api_key":"k-invented","session_cookie":"c-invented"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	var v models.TrackerView
	_ = json.Unmarshal(rec.Body.Bytes(), &v)
	got := mustTracker(t, d, v.ID)
	if got.APIKey != "k-invented" || got.SessionCookie != "c-invented" {
		t.Errorf("create lost its credentials: key=%q cookie=%q", got.APIKey, got.SessionCookie)
	}
}

func putSettingsJSON(t *testing.T, router http.Handler, s models.Settings) models.Settings {
	t.Helper()
	b, _ := json.Marshal(s)
	var body map[string]any
	if err := json.Unmarshal(b, &body); err != nil {
		t.Fatal(err)
	}
	delete(body, "torrent_clients") // kept by /api/clients
	b, _ = json.Marshal(body)
	req := httptest.NewRequest(http.MethodPatch, "/api/settings", bytes.NewReader(b))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("settings: %d %s", rec.Code, rec.Body.String())
	}
	var out models.Settings
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func storeIntegrationSecrets(t *testing.T, d *Deps) {
	t.Helper()
	setStored(t, d, func(s *models.Settings) {
		s.ProwlarrURL, s.ProwlarrAPIKey = "http://prowlarr.internal:9696", "stored-prowlarr-key-invented"
		s.JackettURL, s.JackettAdminPassword = "http://jackett.internal:9117", "stored-jackett-pw-invented"
		s.TorrentClients = []models.TorrentClient{
			quiAt("http://qui.internal:7476", "stored-qui-key-invented"),
			qbAt("http://qbittorrent.internal:8080", "alice", "stored-qbittorrent-pw-invented"),
			delugeAt("http://deluge.internal:8112", "stored-deluge-pw-invented"),
		}
	})
}

func TestSettingsSaveClearsSecretsWhenTheOriginChanges(t *testing.T) {
	d := testDeps(t)
	storeIntegrationSecrets(t, d)
	router := NewRouter(d)

	s := maskSettings(d.Cfg.Settings())
	s.ProwlarrURL = "http://prowlarr.internal:9697" // another port is another origin
	s.JackettURL = "https://jackett.internal:9117"  // and so is another scheme
	reply := putSettingsJSON(t, router, s)

	got := d.Cfg.Settings()
	if got.ProwlarrAPIKey != "" || got.JackettAdminPassword != "" {
		t.Errorf("secrets survived the move: prowlarr=%q jackett=%q", got.ProwlarrAPIKey, got.JackettAdminPassword)
	}
	if reply.ProwlarrAPIKey != "" || reply.JackettAdminPassword != "" {
		t.Errorf("reply still shows stored secrets: prowlarr=%q jackett=%q", reply.ProwlarrAPIKey, reply.JackettAdminPassword)
	}
}

func TestSettingsSaveKeepsSecretsOnTheSameOrigin(t *testing.T) {
	d := testDeps(t)
	storeIntegrationSecrets(t, d)
	router := NewRouter(d)

	s := maskSettings(d.Cfg.Settings())
	s.JackettURL = "http://jackett.internal:9117/" // a trailing slash is the same place
	s.ProwlarrURL = "http://PROWLARR.internal:9696/prowlarr"
	reply := putSettingsJSON(t, router, s)

	got := d.Cfg.Settings()
	if got.ProwlarrAPIKey != "stored-prowlarr-key-invented" || got.JackettAdminPassword != "stored-jackett-pw-invented" {
		t.Errorf("a same-origin save lost a secret: prowlarr=%q jackett=%q", got.ProwlarrAPIKey, got.JackettAdminPassword)
	}
	if reply.ProwlarrAPIKey != maskedKey || reply.JackettAdminPassword != maskedKey {
		t.Errorf("reply Prowlarr key = %q, Jackett password = %q; want the mask", reply.ProwlarrAPIKey, reply.JackettAdminPassword)
	}
	for i, c := range got.TorrentClients {
		if !strings.HasPrefix(c.Password, "stored-") || reply.TorrentClients[i].Password != maskedKey {
			t.Errorf("%s: stored %q, shown as %q", c.ID, c.Password, reply.TorrentClients[i].Password)
		}
	}
}

func TestSettingsSaveTakesAFreshSecretWithTheMove(t *testing.T) {
	d := testDeps(t)
	storeIntegrationSecrets(t, d)
	router := NewRouter(d)

	s := maskSettings(d.Cfg.Settings())
	s.JackettURL, s.JackettAdminPassword = "http://jackett.elsewhere:9117", "new-jackett-pw"
	putSettingsJSON(t, router, s)

	if got := d.Cfg.Settings().JackettAdminPassword; got != "new-jackett-pw" {
		t.Errorf("Jackett password = %q, want the one sent with the move", got)
	}
}

// sendJSON sends body and returns the status, without asserting it.
func sendJSON(t *testing.T, router http.Handler, method, path, body string) int {
	t.Helper()
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
	return rec.Code
}

// A key or cookie typed in an edit panel that still shows the old address is
// refused once another tab has moved the tracker to another origin: stored,
// it would go to the new host on the next refresh. Nothing changes.
func TestTrackerSaveRefusesATypedSecretAfterAMoveElsewhere(t *testing.T) {
	for _, field := range []string{"api_key", "session_cookie"} {
		t.Run(field, func(t *testing.T) {
			d := testDeps(t)
			addSecretTracker(t, d, "tstale", "http://tracker.invalid")
			router := NewRouter(d)
			putTracker(t, router, "tstale", `{"url":"http://elsewhere.invalid"}`) // the other tab

			code := sendJSON(t, router, http.MethodPut, "/api/trackers/tstale",
				`{"`+field+`":"typed-for-the-old-host","expected_url":"http://tracker.invalid"}`)
			if code != http.StatusConflict {
				t.Fatalf("stale-address secret = %d, want 409", code)
			}
			got := mustTracker(t, d, "tstale")
			if got.URL != "http://elsewhere.invalid" || got.APIKey != "" || got.SessionCookie != "" {
				t.Errorf("after the refusal: url=%q key=%q cookie=%q", got.URL, got.APIKey, got.SessionCookie)
			}
		})
	}
}

func TestTrackerSaveTakesATypedSecretForTheShownOrigin(t *testing.T) {
	cases := []struct {
		name, otherTab, body, wantURL string
	}{
		{"unchanged address", "",
			`{"api_key":"typed","expected_url":"http://tracker.invalid"}`, "http://tracker.invalid"},
		{"moved within the origin", `{"url":"http://tracker.invalid/sub"}`,
			`{"api_key":"typed","expected_url":"http://tracker.invalid"}`, "http://tracker.invalid/sub"},
		// The user's own move: the key goes with the address they typed.
		{"address and key together", "",
			`{"url":"http://elsewhere.invalid","api_key":"typed","expected_url":"http://tracker.invalid"}`, "http://elsewhere.invalid"},
		// Without expected_url (a hand-made request) there is nothing to check.
		{"no expected address", "", `{"api_key":"typed"}`, "http://tracker.invalid"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := testDeps(t)
			addSecretTracker(t, d, "tshown", "http://tracker.invalid")
			router := NewRouter(d)
			if c.otherTab != "" {
				putTracker(t, router, "tshown", c.otherTab)
			}
			putTracker(t, router, "tshown", c.body)
			if got := mustTracker(t, d, "tshown"); got.URL != c.wantURL || got.APIKey != "typed" {
				t.Errorf("url=%q key=%q, want %q and the typed key", got.URL, got.APIKey, c.wantURL)
			}
		})
	}
}

// Edits without a new secret are not tied to the shown address: a stale panel
// can still rename, set targets, keep the mask or clear a secret.
func TestTrackerSaveWithoutANewSecretIgnoresAMoveElsewhere(t *testing.T) {
	d := testDeps(t)
	addSecretTracker(t, d, "tother", "http://tracker.invalid")
	router := NewRouter(d)
	putTracker(t, router, "tother", `{"url":"http://elsewhere.invalid"}`)

	const shown = `,"expected_url":"http://tracker.invalid"}`
	putTracker(t, router, "tother", `{"name":"Renamed"`+shown)
	putTracker(t, router, "tother", `{"targets":{"ratio":"1"}`+shown)
	putTracker(t, router, "tother", `{"api_key":"`+maskedKey+`"`+shown)
	putTracker(t, router, "tother", `{"session_cookie":""`+shown)
	if got := mustTracker(t, d, "tother"); got.Name != "Renamed" || got.Targets["ratio"] == "" || got.URL != "http://elsewhere.invalid" {
		t.Errorf("after the edits: name=%q targets=%v url=%q", got.Name, got.Targets, got.URL)
	}
}

// The torrent clients aren't settings to patch: /api/clients logs in before it
// saves one. A page from before it still sends the old names.
func TestSettingsSaveRefusesTorrentClients(t *testing.T) {
	d := testDeps(t)
	storeIntegrationSecrets(t, d)
	router := NewRouter(d)
	before := d.Cfg.Settings().TorrentClients
	for _, body := range []string{
		`{"torrent_clients":[]}`, `{"torrent_clients":null}`, `{"qui_url":"http://attacker.invalid","show_favicons":true}`, `{"qui_enabled_instances":[2]}`,
		`{"qbittorrent_url":"http://attacker.invalid","qbittorrent_password":null}`, `{"deluge_password":"typed"}`, `{"deluge_bar_visible":false}`,
	} {
		if code := sendJSON(t, router, http.MethodPatch, "/api/settings", body); code != http.StatusConflict {
			t.Errorf("%s: status %d, want 409", body, code)
		}
	}
	// JSON names match whatever their case, and so would these.
	for _, body := range []string{`{"TORRENT_CLIENTS":[]}`, `{"Qui_url":"http://attacker.invalid"}`, `{"qbittorrent_paſſword":"typed"}`} {
		if code := sendJSON(t, router, http.MethodPatch, "/api/settings", body); code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", body, code)
		}
	}
	if got := d.Cfg.Settings(); !reflect.DeepEqual(got.TorrentClients, before) || got.ShowFavicons || !reflect.DeepEqual(got.OldClientSettings, models.OldClientSettings{}) {
		t.Errorf("something of it was saved: %+v", got.TorrentClients)
	}
}

// null leaves a setting as it is, so it must not pass for a typed secret: the
// stored one would go to whatever address came with it.
func TestANullSecretDoesNotMoveTheStoredOne(t *testing.T) {
	d := testDeps(t)
	router := NewRouter(d)
	for _, c := range []struct {
		body string
		left func(models.Settings) string
	}{
		{`{"prowlarr_url":"http://attacker.invalid","prowlarr_api_key":null}`, func(s models.Settings) string { return s.ProwlarrAPIKey }},
		{`{"jackett_url":"http://attacker.invalid","jackett_admin_password": null }`, func(s models.Settings) string { return s.JackettAdminPassword }},
	} {
		storeIntegrationSecrets(t, d)
		if code := sendJSON(t, router, http.MethodPatch, "/api/settings", c.body); code != http.StatusOK {
			t.Errorf("%s: status %d", c.body, code)
		}
		if got := c.left(d.Cfg.Settings()); got != "" {
			t.Errorf("%s: the stored secret went along", c.body)
		}
	}
	// With the address left alone it changes nothing.
	storeIntegrationSecrets(t, d)
	if code := sendJSON(t, router, http.MethodPatch, "/api/settings", `{"jackett_admin_password":null}`); code != http.StatusOK || d.Cfg.Settings().JackettAdminPassword == "" {
		t.Errorf("null alone: status %d, password kept %v", code, d.Cfg.Settings().JackettAdminPassword != "")
	}
}
