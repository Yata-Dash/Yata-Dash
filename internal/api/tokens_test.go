package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/crypto/bcrypt"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

// mintToken creates a token through the real handler and returns its
// plaintext + id.
func mintToken(t *testing.T, d *Deps, name string) (token, id string) {
	t.Helper()
	req := httptest.NewRequest("POST", "/api/tokens", strings.NewReader(`{"name":"`+name+`"}`))
	rec := httptest.NewRecorder()
	createToken(d)(rec, req)
	if rec.Code != 200 {
		t.Fatalf("create token: status %d, body %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Token string `json:"token"`
		Info  struct {
			ID     string `json:"id"`
			Prefix string `json:"prefix"`
		} `json:"info"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out.Token, out.Info.ID
}

// TestTokenLifecycle covers create → list (no secrets leaked) → revoke.
func TestTokenLifecycle(t *testing.T) {
	d := testDeps(t)

	// Nameless create is rejected.
	rec := httptest.NewRecorder()
	createToken(d)(rec, httptest.NewRequest("POST", "/api/tokens", strings.NewReader(`{}`)))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("nameless create: status %d, want 400", rec.Code)
	}

	token, id := mintToken(t, d, "Homepage widget")
	if !strings.HasPrefix(token, "yata_") || len(token) != len("yata_")+40 {
		t.Errorf("token format = %q, want yata_ + 40 hex chars", token)
	}

	// List: metadata only — the plaintext and hash must not appear anywhere.
	rec = httptest.NewRecorder()
	listTokens(d)(rec, httptest.NewRequest("GET", "/api/tokens", nil))
	body := rec.Body.String()
	if !strings.Contains(body, "Homepage widget") {
		t.Errorf("list missing token name: %s", body)
	}
	if strings.Contains(body, token) || strings.Contains(body, hashToken(token)) {
		t.Errorf("list leaks token material: %s", body)
	}

	// The prefix shown must actually match the token start.
	var list []tokenView
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if len(list) != 1 || !strings.HasPrefix(token, strings.TrimSuffix(list[0].Prefix, "…")) {
		t.Errorf("prefix %q doesn't match token", list[0].Prefix)
	}

	// Revoke; a second revoke of the same id is a 404.
	if ok, err := d.DB.DeleteAPIToken(id); err != nil || !ok {
		t.Fatalf("revoke: ok=%v err=%v", ok, err)
	}
	if ok, _ := d.DB.DeleteAPIToken(id); ok {
		t.Error("second revoke reported found")
	}
}

// TestTokenAuthGating is the security contract: with an account configured,
// a token unlocks ONLY the read-only integration endpoints — never the
// session-only API — and revocation cuts access immediately.
func TestTokenAuthGating(t *testing.T) {
	d := testDeps(t)
	router := NewRouter(d)

	// Configure login protection so the API actually requires auth.
	hash, _ := bcrypt.GenerateFromPassword([]byte("password123"), bcrypt.MinCost)
	if err := d.DB.SetUser("admin", string(hash)); err != nil {
		t.Fatal(err)
	}

	token, id := mintToken(t, d, "gating test")

	get := func(path string, hdr map[string]string) int {
		req := httptest.NewRequest("GET", path, nil)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec.Code
	}
	bearer := map[string]string{"Authorization": "Bearer " + token}

	// No credentials → 401 on the integration surface.
	if c := get("/api/summary", nil); c != 401 {
		t.Errorf("summary without auth: %d, want 401", c)
	}
	// All three presentation forms work.
	if c := get("/api/summary", bearer); c != 200 {
		t.Errorf("summary with Bearer: %d, want 200", c)
	}
	if c := get("/api/summary", map[string]string{"X-Api-Token": token}); c != 200 {
		t.Errorf("summary with X-Api-Token: %d, want 200", c)
	}
	if c := get("/api/summary?token="+token, nil); c != 200 {
		t.Errorf("summary with ?token=: %d, want 200", c)
	}
	if c := get("/api/history/series?range=48h", bearer); c != 200 {
		t.Errorf("history/series with Bearer: %d, want 200", c)
	}

	// READ-ONLY GUARANTEE: session-only endpoints reject the token.
	for _, path := range []string{"/api/trackers", "/api/settings", "/api/stats", "/api/tokens", "/api/clients/qui/stats", "/api/clients/qui/instances"} {
		if c := get(path, bearer); c != 401 {
			t.Errorf("token accepted on session-only %s: %d, want 401", path, c)
		}
	}
	// The config export is the sharpest case — it is every stored credential —
	// and it is POST-only, so it needs its own check rather than a GET that
	// would pass on a 405 without ever reaching the auth decision.
	{
		req := httptest.NewRequest("POST", "/api/config/export",
			strings.NewReader(`{"password":"password123"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("token accepted on the config export: %d, want 401", rec.Code)
		}
	}

	// Wrong token → 401; revoked token → 401.
	if c := get("/api/summary", map[string]string{"Authorization": "Bearer yata_" + strings.Repeat("0", 40)}); c != 401 {
		t.Errorf("summary with bogus token: %d, want 401", c)
	}
	if _, err := d.DB.DeleteAPIToken(id); err != nil {
		t.Fatal(err)
	}
	if c := get("/api/summary", bearer); c != 401 {
		t.Errorf("summary with revoked token: %d, want 401", c)
	}
}

// tokenCall sends a request carrying a token and returns the status and body.
func tokenCall(d *Deps, method, path, token, body string, hdr ...string) (int, string) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	NewRouter(d).ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

// mintWith creates a token that may do only what's listed.
func mintWith(t *testing.T, d *Deps, access string) (token, id string) {
	t.Helper()
	rec := httptest.NewRecorder()
	createToken(d)(rec, httptest.NewRequest("POST", "/api/tokens", strings.NewReader(`{"name":"x","access":`+access+`}`)))
	var out struct {
		Token string    `json:"token"`
		Info  tokenView `json:"info"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Token == "" {
		t.Fatalf("create token with %s: %d %s", access, rec.Code, rec.Body.String())
	}
	return out.Token, out.Info.ID
}

// TestTokenAccess: a token does what it was given and nothing else, whether
// or not a login is set up, and a change takes effect at once.
func TestTokenAccess(t *testing.T) {
	d := testDeps(t)
	endpoints := map[string][2]string{
		"summary":    {"GET", "/api/summary"},
		"highlights": {"GET", "/api/highlights"},
		"history":    {"GET", "/api/history/series"},
		"standing":   {"GET", "/api/standing"},
		"logins":     {"POST", "/api/logins"},
	}
	check := func(when, token string, allowed ...string) {
		t.Helper()
		for access, e := range endpoints {
			code, body := tokenCall(d, e[0], e[1], token, `{}`)
			may := false
			for _, a := range allowed {
				may = may || a == access
			}
			// A login needs a tracker named, so one that's let in gets a 400.
			if refused := code == http.StatusForbidden; refused == may || (refused && !strings.Contains(body, "token_lacks_access")) {
				t.Errorf("%s: %s %s = %d %s, want allowed %v", when, e[0], e[1], code, body, may)
			}
		}
	}

	history, id := mintWith(t, d, `["history"]`)
	unsaid, _ := mintToken(t, d, "no access given")
	for access := range endpoints {
		token, _ := mintWith(t, d, `["`+access+`"]`)
		check(access+" only", token, access)
	}
	check("no account", history, "history")
	check("none listed", unsaid, "summary", "highlights", "history", "standing")

	hash, _ := bcrypt.GenerateFromPassword([]byte("password123"), bcrypt.MinCost)
	if code, body := tokenCall(d, "PATCH", "/api/tokens/"+id, "", `{"access":["logins","summary","logins"]}`); code != 200 {
		t.Fatalf("change access: %d %s", code, body)
	}
	if err := d.DB.SetUser("admin", string(hash)); err != nil {
		t.Fatal(err)
	}
	check("changed", history, "summary", "logins")

	// A token can't change tokens, its own included.
	if code, _ := tokenCall(d, "PATCH", "/api/tokens/"+id, history, `{"access":["history"]}`); code != http.StatusUnauthorized {
		t.Errorf("a token changed its own access: %d", code)
	}
}

// TestTokenAccessRefusals: an empty or unknown list is refused, not stored.
func TestTokenAccessRefusals(t *testing.T) {
	d := testDeps(t)
	_, id := mintWith(t, d, `["history"]`)
	for _, bad := range []string{`[]`, `["settings"]`, `["summary","everything"]`, `["summary,logins"]`} {
		if code, _ := tokenCall(d, "POST", "/api/tokens", "", `{"name":"x","access":`+bad+`}`); code != http.StatusBadRequest {
			t.Errorf("create with %s: %d, want 400", bad, code)
		}
		if code, _ := tokenCall(d, "PATCH", "/api/tokens/"+id, "", `{"access":`+bad+`}`); code != http.StatusBadRequest {
			t.Errorf("change to %s: %d, want 400", bad, code)
		}
	}
	if code, _ := tokenCall(d, "PATCH", "/api/tokens/nope", "", `{"access":["summary"]}`); code != http.StatusNotFound {
		t.Errorf("change of no token: %d, want 404", code)
	}
	list, _ := d.DB.ListAPITokens()
	if len(list) != 1 || list[0].Access != "history" {
		t.Errorf("stored tokens = %+v, want the one, for history", list)
	}
}

// TestRecordLogin: a script with a logins token reports a page it's on, and
// the tracker on that site is marked logged in now.
func TestRecordLogin(t *testing.T) {
	d := testDeps(t)
	for id, site := range map[string]string{
		"a": "https://alpha.test", "b": "https://www.beta.test:8443/", "s": "https://sub.alpha.test",
		"twin1": "https://twin.test", "twin2": "https://twin.test",
	} {
		if err := d.Cfg.AddTracker(models.Tracker{ID: id, URL: site, Type: "manual"}); err != nil {
			t.Fatal(err)
		}
	}
	token, _ := mintWith(t, d, `["logins"]`)
	stored := func(id string) string {
		tr, _ := d.Cfg.Tracker(id)
		return tr.LastLoginAt
	}
	set := func(id, at string) {
		if err := d.Cfg.UpdateTracker(id, func(tr *models.Tracker) { tr.LastLoginAt = at }); err != nil {
			t.Fatal(err)
		}
	}
	ago := func(by time.Duration) string { return time.Now().Add(-by).UTC().Format(time.RFC3339) }

	for _, tc := range []struct {
		body string
		code int
		id   string // the tracker marked
	}{
		{`{"url":"https://alpha.test/torrents?page=2"}`, 200, "a"},
		{`{"url":"https://WWW.Alpha.test/"}`, 200, "a"},
		{`{"url":"https://forum.alpha.test/"}`, 200, "a"},
		{`{"url":"https://sub.alpha.test/"}`, 200, "s"},
		{`{"url":"https://beta.test/"}`, 200, "b"},
		{`{"tracker_id":"b"}`, 200, "b"},
		{`{"url":"https://notalpha.test/"}`, 404, ""},
		{`{"url":"https://alpha.test.evil.test/"}`, 404, ""},
		{`{"tracker_id":"nope"}`, 404, ""},
		{`{"url":"https://twin.test/"}`, 409, ""},
		{`{"url":""}`, 400, ""},
		{`{}`, 400, ""},
		{`nonsense`, 400, ""},
	} {
		for _, tr := range d.Cfg.Trackers() {
			set(tr.ID, "")
		}
		code, body := tokenCall(d, "POST", "/api/logins", token, tc.body)
		if code != tc.code {
			t.Errorf("%s = %d %s, want %d", tc.body, code, body, tc.code)
		}
		for _, tr := range d.Cfg.Trackers() {
			if marked := tr.LastLoginAt != ""; marked != (tr.ID == tc.id) {
				t.Errorf("%s: tracker %s marked = %v", tc.body, tr.ID, marked)
			}
		}
		if strings.Contains(body, "has_key") {
			t.Errorf("%s answered with the tracker's settings: %s", tc.body, body)
		}
	}

	// It counts as the tracker's last login, like the dashboard's button.
	set("a", "")
	tokenCall(d, "POST", "/api/logins", token, `{"url":"https://alpha.test/"}`)
	merged, err := d.Stats.Merged("a")
	if err != nil || mergedFieldString(merged, "last_login") == "" {
		t.Errorf("last_login = %q (%v), want now", mergedFieldString(merged, "last_login"), err)
	}

	// Another within the hour changes nothing; an older one, or a wrong one in
	// the future, is replaced.
	for at, kept := range map[string]bool{ago(30 * time.Minute): true, ago(2 * time.Hour): false, ago(-48 * time.Hour): false} {
		set("a", at)
		if code, body := tokenCall(d, "POST", "/api/logins", token, `{"url":"https://alpha.test/"}`); code != 200 {
			t.Errorf("repeat = %d %s", code, body)
		}
		if (stored("a") == at) != kept {
			t.Errorf("login at %s kept = %v, want %v", at, stored("a") == at, kept)
		}
	}
}

// TestRecordLoginNeedsItsToken: no page the user visits can report a login for
// them, even with no account set up, but their own script can, though the
// browser marks its request as another site's.
func TestRecordLoginNeedsItsToken(t *testing.T) {
	d := testDeps(t)
	if err := d.Cfg.AddTracker(models.Tracker{ID: "a", URL: "https://alpha.test", Type: "manual"}); err != nil {
		t.Fatal(err)
	}
	logins, _ := mintWith(t, d, `["logins"]`)
	reads, _ := mintToken(t, d, "reads")
	foreign := []string{"Sec-Fetch-Site", "cross-site", "Origin", "chrome-extension://abc"}
	for name, tc := range map[string]struct {
		token string
		code  int
	}{"its token": {logins, 200}, "a reading token": {reads, 403}, "no token": {"", 403}, "a made-up token": {"yata_" + strings.Repeat("0", 40), 403}} {
		code, body := tokenCall(d, "POST", "/api/logins", tc.token, `{"url":"https://alpha.test/"}`, foreign...)
		if code != tc.code {
			t.Errorf("%s: %d %s, want %d", name, code, body, tc.code)
		}
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte("password123"), bcrypt.MinCost)
	if err := d.DB.SetUser("admin", string(hash)); err != nil {
		t.Fatal(err)
	}
	if code, _ := tokenCall(d, "POST", "/api/logins", "", `{"url":"https://alpha.test/"}`); code != http.StatusUnauthorized {
		t.Errorf("no token, account set up: %d, want 401", code)
	}
	if code, _ := tokenCall(d, "POST", "/api/trackers/a/logged-in", logins, `{"at":""}`); code != http.StatusUnauthorized {
		t.Errorf("a token reached the dashboard's own login button: %d, want 401", code)
	}
}

// TestTokenWritesNothingElse: another site that knows a token gets past the
// cross-site check to record a login and nowhere else. It matters most with no
// account set up, where nothing behind the check asks who is calling.
func TestTokenWritesNothingElse(t *testing.T) {
	d := testDeps(t)
	token, _ := mintWith(t, d, `["summary","highlights","history","standing","logins"]`)
	passed := false
	check := blockCrossSite(d)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { passed = true }))
	seen := 0
	err := chi.Walk(NewRouter(d).(chi.Routes), func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if !strings.HasPrefix(route, "/api/") || method == http.MethodGet {
			return nil
		}
		seen++
		req := httptest.NewRequest(method, route+"?token="+token, nil)
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		passed = false
		check.ServeHTTP(httptest.NewRecorder(), req)
		if want := route == "/api/logins"; passed != want {
			t.Errorf("%s %s: let through = %v, want %v", method, route, passed, want)
		}
		return nil
	})
	if err != nil || seen < 30 {
		t.Errorf("tried %d routes (%v)", seen, err)
	}
}

// TestSummaryShape seeds a tracker with stored stats and checks the summary
// payload: display strings + GiB numbers + totals, all from stored data.
func TestSummaryShape(t *testing.T) {
	d := testDeps(t)
	tr := models.Tracker{ID: "tr-sum", Name: "Test Tracker", URL: "https://example.org", Type: "unit3d", Enabled: true}
	if err := d.Cfg.AddTracker(tr); err != nil {
		t.Fatal(err)
	}
	err := d.Stats.SaveAPI("tr-sum", map[string]any{
		"username":    "someone",
		"group":       "Power User",
		"uploaded":    "1.00 TiB",
		"downloaded":  "512.00 GiB",
		"buffer":      "512.00 GiB",
		"ratio":       "2.0",
		"seeding":     42,
		"unread_mail": "true",
	})
	if err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	getSummary(d)(rec, httptest.NewRequest("GET", "/api/summary", nil))
	if rec.Code != 200 {
		t.Fatalf("summary: status %d", rec.Code)
	}
	var out struct {
		Totals   summaryTotals    `json:"totals"`
		Trackers []summaryTracker `json:"trackers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Totals.Trackers != 1 || out.Totals.Enabled != 1 {
		t.Errorf("totals counts = %+v", out.Totals)
	}
	if out.Totals.UploadedGiB != 1024 || out.Totals.DownloadedGiB != 512 {
		t.Errorf("totals sizes = up %v down %v, want 1024/512", out.Totals.UploadedGiB, out.Totals.DownloadedGiB)
	}
	if out.Totals.Ratio == nil || *out.Totals.Ratio != 2 {
		t.Errorf("totals ratio = %v, want 2", out.Totals.Ratio)
	}
	st := out.Trackers[0]
	if st.Uploaded != "1.00 TiB" || st.UploadedGiB == nil || *st.UploadedGiB != 1024 {
		t.Errorf("uploaded = %q / %v", st.Uploaded, st.UploadedGiB)
	}
	if st.Username != "someone" || st.Group != "Power User" || !st.UnreadMail {
		t.Errorf("identity fields = %+v", st)
	}
	if st.Seeding == nil || *st.Seeding != 42 {
		t.Errorf("seeding = %v, want 42", st.Seeding)
	}
	if st.Status != "unknown" { // never refreshed since "boot" in this test
		t.Errorf("status = %q, want unknown", st.Status)
	}
	if st.UpdatedAt == 0 {
		t.Error("updated_at not set from stored layer")
	}
}

// TestTokenLastUsedTouch — a token hit updates last_used_at (throttled writes
// are fine here: the first use always writes).
func TestTokenLastUsedTouch(t *testing.T) {
	d := testDeps(t)
	token, id := mintToken(t, d, "touch test")
	req := httptest.NewRequest("GET", "/api/summary", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	NewRouter(d).ServeHTTP(httptest.NewRecorder(), req)
	list, err := d.DB.ListAPITokens()
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v", err)
	}
	if list[0].ID != id || list[0].LastUsedAt == 0 {
		t.Errorf("last_used_at not touched: %+v", list[0])
	}
	if time.Since(time.Unix(list[0].LastUsedAt, 0)) > time.Minute {
		t.Errorf("last_used_at implausible: %d", list[0].LastUsedAt)
	}
}
