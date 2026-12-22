package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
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
		s.QUIURL, s.QUIAPIKey = "http://qui.internal:7476", "stored-qui-key-invented"
		s.ProwlarrURL, s.ProwlarrAPIKey = "http://prowlarr.internal:9696", "stored-prowlarr-key-invented"
		s.JackettURL, s.JackettAdminPassword = "http://jackett.internal:9117", "stored-jackett-pw-invented"
		s.QBittorrentURL, s.QBittorrentPassword = "http://qbittorrent.internal:8080", "stored-qbittorrent-pw-invented"
		s.DelugeURL, s.DelugePassword = "http://deluge.internal:8112", "stored-deluge-pw-invented"
	})
}

func TestSettingsSaveClearsSecretsWhenTheOriginChanges(t *testing.T) {
	d := testDeps(t)
	storeIntegrationSecrets(t, d)
	router := NewRouter(d)

	s := maskSettings(d.Cfg.Settings())
	s.QUIURL = "http://attacker.invalid:7476"
	s.ProwlarrURL = "http://prowlarr.internal:9697" // another port is another origin
	s.JackettURL = "https://jackett.internal:9117"  // and so is another scheme
	s.QBittorrentURL = "http://qbittorrent.invalid:8080"
	s.DelugeURL = "http://deluge.invalid:8112"
	reply := putSettingsJSON(t, router, s)

	got := d.Cfg.Settings()
	if got.QUIAPIKey != "" || got.ProwlarrAPIKey != "" || got.JackettAdminPassword != "" || got.QBittorrentPassword != "" || got.DelugePassword != "" {
		t.Errorf("secrets survived the move: qui=%q prowlarr=%q jackett=%q qbittorrent=%q deluge=%q",
			got.QUIAPIKey, got.ProwlarrAPIKey, got.JackettAdminPassword, got.QBittorrentPassword, got.DelugePassword)
	}
	if reply.QUIAPIKey != "" || reply.ProwlarrAPIKey != "" || reply.JackettAdminPassword != "" || reply.QBittorrentPassword != "" || reply.DelugePassword != "" {
		t.Errorf("reply still shows stored secrets: qui=%q prowlarr=%q jackett=%q qbittorrent=%q deluge=%q",
			reply.QUIAPIKey, reply.ProwlarrAPIKey, reply.JackettAdminPassword, reply.QBittorrentPassword, reply.DelugePassword)
	}
}

func TestSettingsSaveKeepsSecretsOnTheSameOrigin(t *testing.T) {
	d := testDeps(t)
	storeIntegrationSecrets(t, d)
	router := NewRouter(d)

	s := maskSettings(d.Cfg.Settings())
	s.QUIURL = "http://qui.internal:7476/" // a trailing slash is the same place
	s.ProwlarrURL = "http://PROWLARR.internal:9696/prowlarr"
	reply := putSettingsJSON(t, router, s) // Jackett untouched

	got := d.Cfg.Settings()
	if got.QUIAPIKey != "stored-qui-key-invented" || got.ProwlarrAPIKey != "stored-prowlarr-key-invented" ||
		got.JackettAdminPassword != "stored-jackett-pw-invented" || got.QBittorrentPassword != "stored-qbittorrent-pw-invented" ||
		got.DelugePassword != "stored-deluge-pw-invented" {
		t.Errorf("a same-origin save lost a secret: qui=%q prowlarr=%q jackett=%q qbittorrent=%q deluge=%q",
			got.QUIAPIKey, got.ProwlarrAPIKey, got.JackettAdminPassword, got.QBittorrentPassword, got.DelugePassword)
	}
	if reply.QUIAPIKey != maskedKey || reply.QBittorrentPassword != maskedKey || reply.DelugePassword != maskedKey {
		t.Errorf("reply qui key = %q, qBittorrent password = %q, Deluge's = %q; want the mask", reply.QUIAPIKey, reply.QBittorrentPassword, reply.DelugePassword)
	}
}

func TestSettingsSaveTakesAFreshSecretWithTheMove(t *testing.T) {
	d := testDeps(t)
	storeIntegrationSecrets(t, d)
	router := NewRouter(d)

	s := maskSettings(d.Cfg.Settings())
	s.QUIURL, s.QUIAPIKey = "http://qui.elsewhere:7476", "new-qui-key"
	putSettingsJSON(t, router, s)

	if got := d.Cfg.Settings().QUIAPIKey; got != "new-qui-key" {
		t.Errorf("qui key = %q, want the one sent with the move", got)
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

// The same for a key typed on the settings page: refused once that service's
// address has moved elsewhere, and nothing else in the patch is applied.
func TestSettingsSaveRefusesATypedKeyAfterAMoveElsewhere(t *testing.T) {
	d := testDeps(t)
	storeIntegrationSecrets(t, d)
	router := NewRouter(d)
	if code := sendJSON(t, router, http.MethodPatch, "/api/settings", `{"qui_url":"http://qui.elsewhere:7476"}`); code != http.StatusOK {
		t.Fatalf("move = %d", code)
	}

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPatch, "/api/settings", strings.NewReader(
		`{"qui_api_key":"typed-for-the-old-host","show_favicons":true,"expected":{"qui_url":"http://qui.internal:7476"}}`)))
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale-address key = %d, want 409", rec.Code)
	}
	var reply struct{ Error string }
	_ = json.Unmarshal(rec.Body.Bytes(), &reply)
	if reply.Error != errSettingsOriginMoved.Error() {
		t.Errorf("message = %q, want the conflict on its own", reply.Error)
	}
	got := d.Cfg.Settings()
	if got.QUIAPIKey != "" || got.ShowFavicons {
		t.Errorf("after the refusal: qui key=%q show_favicons=%v", got.QUIAPIKey, got.ShowFavicons)
	}

	// Same origin as shown: accepted, and "expected" is not a stored setting.
	code := sendJSON(t, router, http.MethodPatch, "/api/settings",
		`{"qui_api_key":"typed","expected":{"qui_url":"http://qui.elsewhere:7476/"}}`)
	if code != http.StatusOK || d.Cfg.Settings().QUIAPIKey != "typed" {
		t.Errorf("same-origin key: status %d, key %q", code, d.Cfg.Settings().QUIAPIKey)
	}
	// Other settings from a stale page are unaffected by the shown address.
	code = sendJSON(t, router, http.MethodPatch, "/api/settings",
		`{"show_favicons":true,"expected":{"qui_url":"http://qui.internal:7476"}}`)
	if code != http.StatusOK || !d.Cfg.Settings().ShowFavicons {
		t.Errorf("unrelated setting: status %d", code)
	}
	code = sendJSON(t, router, http.MethodPatch, "/api/settings",
		`{"qbittorrent_password":"typed","expected":{"qbittorrent_url":"http://qbittorrent.old:8080"}}`)
	if code != http.StatusConflict || d.Cfg.Settings().QBittorrentPassword != "stored-qbittorrent-pw-invented" {
		t.Errorf("stale-address qBittorrent password: status %d, want 409 and the stored one kept", code)
	}
	code = sendJSON(t, router, http.MethodPatch, "/api/settings",
		`{"deluge_password":"typed","expected":{"deluge_url":"http://deluge.old:8112"}}`)
	if code != http.StatusConflict || d.Cfg.Settings().DelugePassword != "stored-deluge-pw-invented" {
		t.Errorf("stale-address Deluge password: status %d, want 409 and the stored one kept", code)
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
		{`{"qui_url":"http://attacker.invalid","qui_api_key":null}`, func(s models.Settings) string { return s.QUIAPIKey }},
		{`{"prowlarr_url":"http://attacker.invalid","prowlarr_api_key":null}`, func(s models.Settings) string { return s.ProwlarrAPIKey }},
		{`{"jackett_url":"http://attacker.invalid","jackett_admin_password": null }`, func(s models.Settings) string { return s.JackettAdminPassword }},
		{`{"qbittorrent_url":"http://attacker.invalid","qbittorrent_password":null}`, func(s models.Settings) string { return s.QBittorrentPassword }},
		{`{"deluge_url":"http://attacker.invalid","deluge_password":null}`, func(s models.Settings) string { return s.DelugePassword }},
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
	if code := sendJSON(t, router, http.MethodPatch, "/api/settings", `{"deluge_password":null}`); code != http.StatusOK || d.Cfg.Settings().DelugePassword == "" {
		t.Errorf("null alone: status %d, password kept %v", code, d.Cfg.Settings().DelugePassword != "")
	}
}
