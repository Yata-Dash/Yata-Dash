package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

// A tracker with more than one domain is still one tracker. Prowlarr's stock
// RetroFlix definition ships retroflix.club; RetroFlix itself asks that API
// traffic use retroflix.net, which is what the def calls the URL and what a
// user configures. Matching on the host alone made every import offer the
// .club entry as new — and pre-tick it, because "already added" is what
// disables the checkbox. Removing and re-importing the tracker did not help,
// because the URL that came back was still the alias.
func TestExistingTrackerMatchedByDefAlias(t *testing.T) {
	d := testDeps(t)
	td, ok := d.Reg.TrackerByURL("https://retroflix.net")
	if !ok {
		t.Skip("retroflix def not present")
	}
	if err := d.Cfg.AddTracker(models.Tracker{
		ID: "t1", Name: "RetroFlix", URL: "https://retroflix.net", Type: td.Type,
	}); err != nil {
		t.Fatal(err)
	}

	existing := d.indexExisting()

	// The alias Prowlarr reports, resolved to the same def.
	alias, ok := d.Reg.TrackerByURL("https://retroflix.club")
	if !ok {
		t.Fatal("retroflix.club is not an alias of the retroflix def — the premise of this test is gone")
	}
	if alias.Key != td.Key {
		t.Fatalf("alias resolved to def %q, want %q", alias.Key, td.Key)
	}
	if !existing.has("https://retroflix.club", alias.Key) {
		t.Error("an alias of a configured tracker was reported as not yet added")
	}

	// The exact URL still matches, by host, with no def involved.
	if !existing.has("https://retroflix.net", "") {
		t.Error("the configured URL itself was reported as not yet added")
	}

	// And an unrelated tracker is still importable — the def check must not
	// turn into "anything with a def is already here".
	if existing.has("https://not-a-tracker.example", "") {
		t.Error("an unconfigured tracker was reported as already added")
	}
}

// A manually-added tracker has no def, so only its host can identify it.
func TestExistingTrackerWithoutDefMatchesByHost(t *testing.T) {
	d := testDeps(t)
	if err := d.Cfg.AddTracker(models.Tracker{
		ID: "t1", Name: "Homegrown", URL: "https://homegrown.example", Type: "unit3d",
	}); err != nil {
		t.Fatal(err)
	}
	existing := d.indexExisting()
	if !existing.has("https://homegrown.example/", "") {
		t.Error("trailing slash defeated the host match")
	}
	if !existing.has("HTTP://WWW.Homegrown.Example", "") {
		t.Error("scheme/www/case defeated the host match")
	}
	if existing.has("https://elsewhere.example", "") {
		t.Error("an unrelated host matched")
	}
}

// Prowlarr's API sends "********" for a secret of a built-in indexer. That is
// no key, but the import says Prowlarr has one.
func TestProwlarrImportLeavesOutMaskedKeys(t *testing.T) {
	const indexer = `{"name":%q,"enable":true,"privacy":"private","implementation":%q,"fields":[
		{"name":"baseUrl","value":"https://%s.example.com/"},
		{"name":%q,"privacy":%q,"value":%q}]}`
	cases := []struct {
		name, implementation, field, privacy, value string
		wantKey                                     string
		wantMasked                                  bool
	}{
		{"native-key", "Redacted", "apikey", "apiKey", "********", "", true},
		{"native-key-as-password", "Example", "apiKey", "password", "********", "", true},
		{"native-real-key", "Example", "apikey", "normal", "k-invented", "k-invented", false},
		{"native-no-key", "Redacted", "apikey", "apiKey", "", "", false},
		{"native-password", "AvistaZ", "password", "password", "********", "", false},
		{"cardigann", "Cardigann", "apikey", "normal", "k-invented", "k-invented", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, "["+indexer+"]", c.name, c.implementation, c.name, c.field, c.privacy, c.value)
			}))
			defer srv.Close()

			rec := postJSON(t, NewRouter(testDeps(t)), "/api/prowlarr/indexers",
				fmt.Sprintf(`{"url":%q,"api_key":"p-invented"}`, srv.URL))
			if rec.Code != http.StatusOK {
				t.Fatalf("fetch: %d %s", rec.Code, rec.Body.String())
			}
			var got []prowlarrIndexer
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || len(got) != 1 {
				t.Fatalf("got %d indexers, err %v", len(got), err)
			}
			if got[0].APIKey != c.wantKey || got[0].HasAPIKey != (c.wantKey != "") || got[0].APIKeyMasked != c.wantMasked {
				t.Errorf("api_key=%q has_api_key=%v api_key_masked=%v, want %q, %v, %v",
					got[0].APIKey, got[0].HasAPIKey, got[0].APIKeyMasked, c.wantKey, c.wantKey != "", c.wantMasked)
			}
		})
	}
}

// Usenet indexers are no trackers, so the import doesn't list them.
func TestProwlarrImportLeavesOutUsenet(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[
			{"name":"news","protocol":"usenet","indexerUrls":["https://news.example.com"]},
			{"name":"tracker","protocol":"torrent","indexerUrls":["https://tracker.example.com"]},
			{"name":"unsaid","indexerUrls":["https://unsaid.example.com"]}]`)
	}))
	defer srv.Close()
	rec := postJSON(t, NewRouter(testDeps(t)), "/api/prowlarr/indexers", fmt.Sprintf(`{"url":%q,"api_key":"p-invented"}`, srv.URL))
	var got []prowlarrIndexer
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("%d %s: %v", rec.Code, rec.Body.String(), err)
	}
	var names []string
	for _, ix := range got {
		names = append(names, ix.Name)
	}
	if strings.Join(names, " ") != "tracker unsaid" {
		t.Errorf("listed %q, want tracker and unsaid", names)
	}
}

// An all-asterisk key or cookie is refused, and an edit that sends one leaves
// the stored secrets alone.
func TestTrackerSaveRefusesRedactedSecrets(t *testing.T) {
	for _, field := range []string{"api_key", "session_cookie"} {
		t.Run(field, func(t *testing.T) {
			d := testDeps(t)
			addSecretTracker(t, d, "tmask", "http://tracker.invalid")
			router := NewRouter(d)

			rec := postJSON(t, router, "/api/trackers", `{"url":"https://new.invalid","`+field+`":"********"}`)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("create = %d, want 400", rec.Code)
			}
			if n := len(d.Cfg.Trackers()); n != 1 {
				t.Errorf("%d trackers after the refused create, want 1", n)
			}

			if code := sendJSON(t, router, http.MethodPut, "/api/trackers/tmask", `{"`+field+`":" ******** "}`); code != http.StatusBadRequest {
				t.Errorf("update = %d, want 400", code)
			}
			got := mustTracker(t, d, "tmask")
			if got.APIKey != storedTrackerKey || got.SessionCookie != storedTrackerCookie {
				t.Errorf("after the refusal: key=%q cookie=%q", got.APIKey, got.SessionCookie)
			}
		})
	}
}
