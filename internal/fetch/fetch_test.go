package fetch

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/defs"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/parse"
)

func gazelleJSONRegistry(t *testing.T, baseURL string) *defs.Registry {
	t.Helper()
	dir := t.TempDir()
	for _, sub := range []string{"types", "trackers"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	typeJSON := `{"schema_version":1,"key":"gazelle_json","label":"Gazelle JSON API",
		"api":{"kind":"gazelle_json","required_fields":[]}}`
	trackerJSON := fmt.Sprintf(`{"schema_version":1,"key":"redacted",
		"name":"Redacted","abbr":"RED","url":%q,"type":"gazelle_json"}`, baseURL)
	if err := os.WriteFile(filepath.Join(dir, "types", "gazelle_json.json"), []byte(typeJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "trackers", "redacted.json"), []byte(trackerJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := defs.Load(dir)
	if err != nil {
		t.Fatalf("defs.Load: %v", err)
	}
	return reg
}

func gazelleGamesRegistry(t *testing.T, baseURL string) *defs.Registry {
	t.Helper()
	dir := t.TempDir()
	for _, sub := range []string{"types", "trackers"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	typeJSON := `{"schema_version":1,"key":"gazelle_games","label":"GazelleGames API",
		"api":{"kind":"gazelle_games","required_fields":[]}}`
	trackerJSON := fmt.Sprintf(`{"schema_version":1,"key":"gazellegames",
		"name":"GazelleGames","abbr":"GGn","url":%q,"type":"gazelle_games"}`, baseURL)
	if err := os.WriteFile(filepath.Join(dir, "types", "gazelle_games.json"), []byte(typeJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "trackers", "gazellegames.json"), []byte(trackerJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := defs.Load(dir)
	if err != nil {
		t.Fatalf("defs.Load: %v", err)
	}
	return reg
}

func TestFetchUnit3DBlutopiaResponseShape(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/user" {
			t.Errorf("path = %q, want /api/user", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer sekrit" {
			t.Errorf("Authorization = %q, want Bearer API key", got)
		}
		fmt.Fprint(w, `{
			"username":"testuser","group":"BluUser",
			"uploaded":400,"downloaded":100,"ratio":4,"buffer":900,
			"seeding":12,"leeching":0,"seedbonus":"1234.50","hit_and_runs":0
		}`)
	}))
	defer ts.Close()

	reg, err := defs.Load("../../defs")
	if err != nil {
		t.Fatalf("defs.Load: %v", err)
	}
	c := NewClient(reg, "")
	data, ferr := c.Fetch(models.Tracker{URL: ts.URL, Type: "unit3d", APIKey: "sekrit"})
	if ferr != nil {
		t.Fatalf("Fetch: %v", ferr)
	}
	want := map[string]any{
		"username": "testuser", "group": "BluUser",
		"uploaded": "400 B", "downloaded": "100 B", "ratio": 4.0, "buffer": "900 B",
		"seeding": 12.0, "leeching": 0.0, "bonus_points": "1234.50", "hit_and_runs": 0.0,
	}
	for key, expected := range want {
		if got := data[key]; got != expected {
			t.Errorf("%s = %#v, want %#v", key, got, expected)
		}
	}
	if _, ok := data["seedbonus"]; ok {
		t.Errorf("seedbonus alias should be normalized: %+v", data)
	}
}

func TestFetchUnit3DReelFliXResponseShape(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/user" {
			t.Errorf("path = %q, want /api/user", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer sekrit" {
			t.Errorf("Authorization = %q, want Bearer API key", got)
		}
		w.Header().Set("X-RateLimit-Limit", "30")
		fmt.Fprint(w, `{
			"username":"testuser","group":"User",
			"uploaded":"80.00 GiB","downloaded":"10.00 GiB","ratio":"8.00","buffer":"90.00 GiB",
			"seeding":3,"leeching":0,"seedbonus":"1234.50","hit_and_runs":0
		}`)
	}))
	defer ts.Close()

	reg, err := defs.Load("../../defs")
	if err != nil {
		t.Fatalf("defs.Load: %v", err)
	}
	c := NewClient(reg, "")
	data, ferr := c.Fetch(models.Tracker{URL: ts.URL, Type: "unit3d", APIKey: "sekrit"})
	if ferr != nil {
		t.Fatalf("Fetch: %v", ferr)
	}
	want := map[string]any{
		"username": "testuser", "group": "User",
		"uploaded": "80.00 GiB", "downloaded": "10.00 GiB", "ratio": "8.00", "buffer": "90.00 GiB",
		"seeding": 3.0, "leeching": 0.0, "bonus_points": "1234.50", "hit_and_runs": 0.0,
	}
	for key, expected := range want {
		if got := data[key]; got != expected {
			t.Errorf("%s = %#v, want %#v", key, got, expected)
		}
	}
}

func TestFetchUnit3DUploadCXResponseShape(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/user" {
			t.Errorf("path = %q, want /api/user", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer sekrit" {
			t.Errorf("Authorization = %q, want Bearer API key", got)
		}
		w.Header().Set("X-RateLimit-Limit", "30")
		fmt.Fprint(w, `{
			"username":"testuser","group":"User",
			"uploaded":"96.00 GiB","downloaded":"24.00 GiB","ratio":"4.00","buffer":"72.00 GiB",
			"seeding":7,"leeching":0,"seedbonus":"1234.50","hit_and_runs":0
		}`)
	}))
	defer ts.Close()

	reg, err := defs.Load("../../defs")
	if err != nil {
		t.Fatalf("defs.Load: %v", err)
	}
	c := NewClient(reg, "")
	data, ferr := c.Fetch(models.Tracker{URL: ts.URL, Type: "unit3d", APIKey: "sekrit"})
	if ferr != nil {
		t.Fatalf("Fetch: %v", ferr)
	}
	want := map[string]any{
		"username": "testuser", "group": "User",
		"uploaded": "96.00 GiB", "downloaded": "24.00 GiB", "ratio": "4.00", "buffer": "72.00 GiB",
		"seeding": 7.0, "leeching": 0.0, "bonus_points": "1234.50", "hit_and_runs": 0.0,
	}
	for key, expected := range want {
		if got := data[key]; got != expected {
			t.Errorf("%s = %#v, want %#v", key, got, expected)
		}
	}
}

func TestFetchAnimeBytesPersonalStats(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/stats/personal" {
			t.Errorf("path = %q, want /api/stats/personal", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer sekrit" {
			t.Errorf("Authorization = %q, want Bearer API key", got)
		}
		fmt.Fprint(w, `{
			"success":true,
			"yen":{"current":4321,"per_day":24,"per_hour":1},
			"hnrs":{"potential":1,"active":0},
			"upload":{"raw":8589934592,"account":10737418240},
			"download":{"raw":4294967296,"account":5368709120},
			"torrents":{"uploaded":12,"pruned":2},
			"tracker":{"seeding":9,"leeching":0,"snatched":15,"seed_size":21474836480,"avg_seed_time":2592000},
			"class":"Power User"
		}`)
	}))
	defer ts.Close()

	c := NewClient(animeBytesRegistry(t, ts.URL), "")
	data, ferr := c.Fetch(models.Tracker{URL: ts.URL, Type: "custom", APIKey: "sekrit"})
	if ferr != nil {
		t.Fatalf("Fetch: %v", ferr)
	}
	want := map[string]any{
		"group": "Power User", "uploaded": "10.00 GiB", "downloaded": "5.00 GiB",
		"ratio": 2.0, "buffer": "5.00 GiB", "bonus_points": 4321.0,
		"hit_and_runs": 0, "uploads_approved": 12, "seeding": 9,
		"leeching": 0, "snatched": 15, "seed_size": "20.00 GiB",
		"avg_seed_time": 2592000,
	}
	for key, expected := range want {
		if got := data[key]; got != expected {
			t.Errorf("%s = %#v, want %#v", key, got, expected)
		}
	}
}

func animeBytesRegistry(t *testing.T, baseURL string) *defs.Registry {
	t.Helper()
	dir := t.TempDir()
	for _, sub := range []string{"types", "trackers"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	typeJSON := `{"schema_version":1,"key":"custom","label":"Custom API",
		"api":{"kind":"custom"},"scrape":{"skip_html_scrape":true}}`
	trackerJSON := fmt.Sprintf(`{
		"schema_version":1,"key":"animebytes","name":"AnimeBytes","abbr":"AB",
		"url":%q,"type":"custom",
		"api":{
			"path":"/api/stats/personal","auth_method":"api_key_header",
			"success_field":"success","success_value":"true",
			"field_map":{
				"class":"group","yen.current":"bonus_points","hnrs.active":"hit_and_runs",
				"torrents.uploaded":"uploads_approved","tracker.seeding":"seeding",
				"tracker.leeching":"leeching","tracker.snatched":"snatched",
				"tracker.avg_seed_time":"avg_seed_time"
			},
			"byte_fields":{
				"upload.account":"uploaded","download.account":"downloaded",
				"tracker.seed_size":"seed_size"
			},
			"buffer_from_bytes":true,"ratio_from_bytes":true
		}
	}`, baseURL)
	if err := os.WriteFile(filepath.Join(dir, "types", "custom.json"), []byte(typeJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "trackers", "animebytes.json"), []byte(trackerJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := defs.Load(dir)
	if err != nil {
		t.Fatalf("defs.Load: %v", err)
	}
	return reg
}

func TestFetchBTNJSONRPCUserInfo(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/" {
			t.Errorf("request = %s %s, want POST /", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("Content-Type = %q, want application/json", got)
		}
		var body struct {
			JSONRPC string   `json:"jsonrpc"`
			Method  string   `json:"method"`
			Params  []string `json:"params"`
			ID      int      `json:"id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body.JSONRPC != "2.0" || body.Method != "userInfo" || body.ID != 1 || len(body.Params) != 1 || body.Params[0] != "sekrit" {
			t.Errorf("JSON-RPC body = %+v", body)
		}
		fmt.Fprint(w, `{"id":1,"result":{
			"UserID":"24","Username":"testuser","Email":"test@example.invalid",
			"Upload":"429496729600","Download":"107374182400",
			"Lumens":"3","Bonus":"100000.0","JoinDate":"1704067200",
			"Title":"fixture title","Enabled":"1","Paranoia":"0","Invites":"2",
			"Snatches":"40","UploadsSnatched":"60","Class":"Member",
			"ClassLevel":"100","HnR":"0"
		}}`)
	}))
	defer ts.Close()

	c := NewClient(btnRegistry(t, ts.URL), "")
	data, ferr := c.Fetch(models.Tracker{URL: "https://broadcasthe.test", Type: "custom", APIKey: "sekrit"})
	if ferr != nil {
		t.Fatalf("Fetch: %v", ferr)
	}
	want := map[string]any{
		"username": "testuser", "group": "Member", "uploaded": "400.00 GiB",
		"downloaded": "100.00 GiB", "total_transfer": "500.00 GiB",
		"bonus_points": "100000.0", "join_date": "2024-01-01", "invites": "2",
		"snatched": 100, "hit_and_runs": "0", "lumens": "3",
	}
	for key, expected := range want {
		if got := data[key]; got != expected {
			t.Errorf("%s = %#v, want %#v", key, got, expected)
		}
	}
	for _, sensitive := range []string{"UserID", "Email", "Title", "ClassLevel"} {
		if _, ok := data[sensitive]; ok {
			t.Errorf("sensitive/irrelevant field %s must not be returned", sensitive)
		}
	}
}

func TestFetchBTNJSONRPCErrorEnvelope(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"error":{"code":401,"message":"invalid API key"}}`)
	}))
	defer ts.Close()

	c := NewClient(btnRegistry(t, ts.URL), "")
	_, ferr := c.Fetch(models.Tracker{URL: "https://broadcasthe.test", Type: "custom", APIKey: "sekrit"})
	if ferr == nil || ferr.Kind != "api_error" {
		t.Fatalf("Fetch error = %v, want api_error", ferr)
	}
}

func btnRegistry(t *testing.T, baseURL string) *defs.Registry {
	t.Helper()
	dir := t.TempDir()
	for _, sub := range []string{"types", "trackers"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	typeJSON := `{"schema_version":1,"key":"custom","label":"Custom API",
		"api":{"kind":"custom"},"scrape":{"skip_html_scrape":true}}`
	trackerJSON := fmt.Sprintf(`{
		"schema_version":1,"key":"btn","name":"BroadcastTheNet","abbr":"BTN",
		"url":"https://broadcasthe.test","type":"custom",
		"api":{
			"base_url":%q,"path":"/","auth_method":"api_key_json_rpc","json_rpc_method":"userInfo",
			"field_map":{
				"result.Username":"username","result.Class":"group",
				"result.Bonus":"bonus_points","result.Invites":"invites",
				"result.HnR":"hit_and_runs","result.Lumens":"lumens"
			},
			"sum_fields":{"snatched":["result.Snatches","result.UploadsSnatched"]},
			"byte_fields":{"result.Upload":"uploaded","result.Download":"downloaded"},
			"sum_bytes_fields":{"total_transfer":["result.Upload","result.Download"]},
			"unix_fields":{"result.JoinDate":"join_date"}
		}
	}`, baseURL)
	if err := os.WriteFile(filepath.Join(dir, "types", "custom.json"), []byte(typeJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "trackers", "btn.json"), []byte(trackerJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := defs.Load(dir)
	if err != nil {
		t.Fatalf("defs.Load: %v", err)
	}
	return reg
}

func TestFetchGazelleMergesStandardEndpoints(t *testing.T) {
	seen := map[string]int{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "sekrit" {
			t.Errorf("Authorization = %q, want raw API key", got)
		}
		action := r.URL.Query().Get("action")
		seen[action]++
		w.Header().Set("Content-Type", "application/json")
		switch action {
		case "index":
			fmt.Fprint(w, `{"status":"success","response":{
				"username":"listener","id":42,"giftTokens":30,"meritTokens":109,
				"userstats":{"uploaded":300,"downloaded":100,"ratio":3,"requiredratio":0.6,"class":"Elite"}
			}}`)
		case "user":
			if got := r.URL.Query().Get("id"); got != "42" {
				t.Errorf("user id = %q, want 42", got)
			}
			fmt.Fprint(w, `{"status":"success","response":{
				"username":"listener",
				"stats":{"joinedDate":"2025-02-03 04:05:06","uploaded":300,"downloaded":100,"ratio":3,"buffer":200,"requiredRatio":0.6},
				"personal":{"class":"Elite","warned":false,"enabled":true},
				"community":{"posts":1,"requestsFilled":2,"perfectFlacs":500,"uploaded":50,"groups":510,"seeding":20,"leeching":1,"snatched":30,"invited":4}
			}}`)
		case "community_stats":
			if got := r.URL.Query().Get("userid"); got != "42" {
				t.Errorf("community_stats userid = %q, want 42", got)
			}
			fmt.Fprint(w, `{"status":"success","response":{"leeching":1,"seeding":"20","snatched":"30","seedingsize":"476.55 GB"}}`)
		default:
			http.Error(w, "unexpected action", http.StatusBadRequest)
		}
	}))
	defer ts.Close()

	c := NewClient(gazelleJSONRegistry(t, ts.URL), "")
	data, ferr := c.Fetch(models.Tracker{URL: ts.URL, Type: "gazelle_json", APIKey: "sekrit"})
	if ferr != nil {
		t.Fatalf("Fetch: %v", ferr)
	}
	want := map[string]any{
		"username": "listener", "user_id": "42", "group": "Elite",
		"uploaded": "300 B", "downloaded": "100 B", "buffer": "200 B",
		"ratio": 3.0, "required_ratio": 0.6, "fl_tokens": 139.0,
		"join_date": "2025-02-03", "warnings": 0, "seeding": 20,
		"leeching": 1, "snatched": 30, "users_invited": 4,
		"uploads_approved": 50, "requests_filled": 2, "forum_posts": 1,
		"groups_uploaded": 510, "perfect_flacs": 500, "seed_size": "476.55 GB",
	}
	for key, expected := range want {
		if got := data[key]; got != expected {
			t.Errorf("%s = %#v, want %#v", key, got, expected)
		}
	}
	for _, action := range []string{"index", "user", "community_stats"} {
		if seen[action] != 1 {
			t.Errorf("%s calls = %d, want 1", action, seen[action])
		}
	}
}

func TestFetchGazelleJSONRejectsFailureEnvelope(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"status":"failure","error":"User scope required"}`)
	}))
	defer ts.Close()

	c := NewClient(gazelleJSONRegistry(t, ts.URL), "")
	_, ferr := c.Fetch(models.Tracker{URL: ts.URL, Type: "gazelle_json", APIKey: "sekrit"})
	if ferr == nil || ferr.Kind != "api_error" {
		t.Fatalf("Fetch error = %v, want api_error", ferr)
	}
	if ferr.Err == nil || ferr.Err.Error() != "User scope required" {
		t.Fatalf("Fetch error detail = %v, want API message", ferr.Err)
	}
}

// TestFetchGazelleJSONCommunityStatsFailureIsNotFatal verifies a Gazelle fork
// that doesn't support the community_stats action (verified on Orpheus,
// which returns {"status":"failure","error":"failure","response":[]}) still
// returns the index+user data instead of failing the whole fetch —
// community_stats' only real contribution is the supplementary seed_size
// field; its leeching/seeding/snatched are already sourced from `user`.
func TestFetchGazelleJSONCommunityStatsFailureIsNotFatal(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		action := r.URL.Query().Get("action")
		w.Header().Set("Content-Type", "application/json")
		switch action {
		case "index":
			fmt.Fprint(w, `{"status":"success","response":{
				"username":"listener","id":42,
				"userstats":{"uploaded":300,"downloaded":100,"ratio":3,"requiredratio":0.6,"class":"Elite"}
			}}`)
		case "user":
			fmt.Fprint(w, `{"status":"success","response":{
				"username":"listener",
				"stats":{"joinedDate":"2025-02-03 04:05:06","uploaded":300,"downloaded":100,"ratio":3,"buffer":200,"requiredRatio":0.6},
				"personal":{"class":"Elite","warned":false,"enabled":true},
				"community":{"posts":1,"requestsFilled":2,"perfectFlacs":500,"uploaded":50,"groups":510,"seeding":20,"leeching":1,"snatched":30,"invited":4}
			}}`)
		case "community_stats":
			fmt.Fprint(w, `{"status":"failure","error":"failure","response":[]}`)
		default:
			http.Error(w, "unexpected action", http.StatusBadRequest)
		}
	}))
	defer ts.Close()

	c := NewClient(gazelleJSONRegistry(t, ts.URL), "")
	data, ferr := c.Fetch(models.Tracker{URL: ts.URL, Type: "gazelle_json", APIKey: "sekrit"})
	if ferr != nil {
		t.Fatalf("Fetch: %v, want success despite community_stats failing", ferr)
	}
	if data["username"] != "listener" || data["seeding"] != 20 {
		t.Errorf("core index/user data missing: %+v", data)
	}
	if _, ok := data["seed_size"]; ok {
		t.Errorf("seed_size = %#v, want absent (community_stats failed)", data["seed_size"])
	}
}

// forkFetch fetches from a made-up Gazelle fork whose def adds defExtra, with
// the given stats in its user answer. It returns the stats and how often each
// action was asked for.
func forkFetch(t *testing.T, defExtra, userStats string) (map[string]any, map[string]int) {
	t.Helper()
	seen := map[string]int{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		action := r.URL.Query().Get("action")
		seen[action]++
		switch action {
		case "index":
			fmt.Fprint(w, `{"status":"success","response":{"username":"alice","id":42,"passkey":"hush",
				"notifications":{"messages":2,"notifications":0},
				"userstats":{"ratio":-1,"bonusPoints":12.5,"tokens":3,"class":"Crust"}}}`)
		case "user":
			fmt.Fprintf(w, `{"status":"success","response":{"username":"alice","stats":{%s},
				"personal":{"class":"Crust"},"community":{"seeding":1}}}`, userStats)
		case "rank_progress":
			fmt.Fprint(w, `{"status":"success","response":{"actual":1073741824,"seeding":99,"hnr":{"open":1}}}`)
		default:
			fmt.Fprint(w, `{"status":"failure","error":"failure","response":[]}`)
		}
	}))
	t.Cleanup(ts.Close)
	dir := t.TempDir()
	for name, body := range map[string]string{
		"types/gazelle_json.json": `{"schema_version":1,"key":"gazelle_json","label":"Gazelle","api":{"kind":"gazelle_json"}}`,
		"trackers/bakery.json": fmt.Sprintf(`{"schema_version":1,"key":"bakery","name":"Bakery","abbr":"BK",
			"url":%q,"type":"gazelle_json"%s}`, ts.URL, defExtra),
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	reg, err := defs.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	data, ferr := NewClient(reg, "").Fetch(models.Tracker{URL: ts.URL, Type: "gazelle_json", APIKey: "sekrit"})
	if ferr != nil {
		t.Fatalf("Fetch: %v", ferr)
	}
	return data, seen
}

// TestFetchGazelleJSONDefMappings: a def can ask for more of ajax.php's actions
// and map values out of any answer, without replacing what the fetcher reads.
func TestFetchGazelleJSONDefMappings(t *testing.T) {
	data, seen := forkFetch(t, `,
		"api":{"ajax_actions":["rank_progress","not_there"],
			"field_map":{"index.userstats.bonusPoints":"bonus_points","index.userstats.tokens":"fl_tokens",
				"rank_progress.hnr.open":"hit_and_runs","rank_progress.seeding":"seeding","not_there.x":"invites"},
			"byte_fields":{"rank_progress.actual":"real_uploaded"},
			"bool_fields":{"index.notifications.messages":"unread_mail","index.notifications.notifications":"unread_notifications"}},
		"capabilities":{"api_stats_omit":["seed_size"]}`,
		`"uploaded":3221225472,"downloaded":1073741824,"ratio":3`)
	for key, want := range map[string]any{
		"bonus_points": 12.5, "fl_tokens": 3.0, "hit_and_runs": 1, "real_uploaded": "1.00 GiB",
		"unread_mail": "true", "unread_notifications": "false", "seeding": 1, "uploaded": "3.00 GiB",
	} {
		if data[key] != want {
			t.Errorf("%s = %#v, want %#v", key, data[key], want)
		}
	}
	for _, key := range []string{"invites", "passkey", "seed_size"} {
		if v, ok := data[key]; ok {
			t.Errorf("%s = %#v, want it left out", key, v)
		}
	}
	if seen["rank_progress"] != 1 || seen["community_stats"] != 0 {
		t.Errorf("requests = %v, want one rank_progress, and no community_stats for a def without a seed size", seen)
	}
}

// TestFetchGazelleJSONUnreportedStats: a stat the fork doesn't report isn't
// shown as 0, and having downloaded nothing is an infinite ratio, not none.
func TestFetchGazelleJSONUnreportedStats(t *testing.T) {
	data, seen := forkFetch(t, "", `"uploaded":3221225472,"downloaded":0,"ratio":0`)
	if data["ratio"] != "Infinity" || data["buffer"] != "3.00 GiB" {
		t.Errorf("ratio = %#v, buffer = %#v, want Infinity and 3.00 GiB", data["ratio"], data["buffer"])
	}
	if v, ok := data["fl_tokens"]; ok {
		t.Errorf("fl_tokens = %#v, want it left out", v)
	}
	if seen["community_stats"] != 1 {
		t.Errorf("requests = %v, want community_stats tried once", seen)
	}
	data, _ = forkFetch(t, "", `"uploaded":0,"downloaded":0,"ratio":0`)
	if v, ok := data["ratio"]; ok {
		t.Errorf("ratio with no traffic = %#v, want none", v)
	}
}

// TestFetchGazelleJSONToleratesStringRatio covers a fork whose
// user.stats.ratio comes back as a JSON string ("38.17869") where
// every other observed gazelle_json fork sends a number, which would
// otherwise fail json.Unmarshal into a float64 field.
func TestFetchGazelleJSONToleratesStringRatio(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		action := r.URL.Query().Get("action")
		w.Header().Set("Content-Type", "application/json")
		switch action {
		case "index":
			fmt.Fprint(w, `{"status":"success","response":{
				"username":"listener","id":42,
				"userstats":{"uploaded":300,"downloaded":100,"ratio":3,"requiredratio":0.6,"class":"Power User"}
			}}`)
		case "user":
			fmt.Fprint(w, `{"status":"success","response":{
				"username":"listener",
				"stats":{"joinedDate":"2025-02-03 04:05:06","uploaded":300,"downloaded":100,"ratio":"3.14159","requiredRatio":0.6},
				"personal":{"class":"Power User","warned":false,"enabled":true},
				"community":{"posts":1,"requestsFilled":2,"perfectFlacs":0,"uploaded":26,"groups":26,"seeding":50,"leeching":0,"snatched":22,"invited":0}
			}}`)
		case "community_stats":
			fmt.Fprint(w, `{"status":"success","response":{"leeching":0,"seeding":"47","snatched":"22"}}`)
		default:
			http.Error(w, "unexpected action", http.StatusBadRequest)
		}
	}))
	defer ts.Close()

	c := NewClient(gazelleJSONRegistry(t, ts.URL), "")
	data, ferr := c.Fetch(models.Tracker{URL: ts.URL, Type: "gazelle_json", APIKey: "sekrit"})
	if ferr != nil {
		t.Fatalf("Fetch: %v, want success despite string ratio", ferr)
	}
	if data["ratio"] != 3.14159 {
		t.Errorf("ratio = %#v, want 3.14159", data["ratio"])
	}
}

// TestFetchGazelleJSONToleratesStringRequiredRatio covers the same shape as
// the string-ratio test above, but for stats.requiredRatio — the sibling
// field, formatted the same string way, that would otherwise have failed the
// whole /user unmarshal.
func TestFetchGazelleJSONToleratesStringRequiredRatio(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		action := r.URL.Query().Get("action")
		w.Header().Set("Content-Type", "application/json")
		switch action {
		case "index":
			fmt.Fprint(w, `{"status":"success","response":{
				"username":"listener","id":42,
				"userstats":{"uploaded":300,"downloaded":100,"ratio":3,"requiredratio":0.6,"class":"Power User"}
			}}`)
		case "user":
			fmt.Fprint(w, `{"status":"success","response":{
				"username":"listener",
				"stats":{"joinedDate":"2025-02-03 04:05:06","uploaded":300,"downloaded":100,"ratio":"3.14159","requiredRatio":"0.60000"},
				"personal":{"class":"Power User","warned":false,"enabled":true},
				"community":{"posts":1,"requestsFilled":2,"perfectFlacs":0,"uploaded":26,"groups":26,"seeding":50,"leeching":0,"snatched":22,"invited":0}
			}}`)
		case "community_stats":
			fmt.Fprint(w, `{"status":"success","response":{"leeching":0,"seeding":"47","snatched":"22"}}`)
		default:
			http.Error(w, "unexpected action", http.StatusBadRequest)
		}
	}))
	defer ts.Close()

	c := NewClient(gazelleJSONRegistry(t, ts.URL), "")
	data, ferr := c.Fetch(models.Tracker{URL: ts.URL, Type: "gazelle_json", APIKey: "sekrit"})
	if ferr != nil {
		t.Fatalf("Fetch: %v, want success despite string requiredRatio", ferr)
	}
	if data["required_ratio"] != 0.6 {
		t.Errorf("required_ratio = %#v, want 0.6", data["required_ratio"])
	}
}

// A reply that can't be read says what shape it had, as for any Gazelle JSON
// API, without the account's values.
func TestFetchGazelleGamesParseErrorGivesBodyShape(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"status":["success"],"response":{"username":"alice"}}`)
	}))
	defer ts.Close()

	c := NewClient(gazelleGamesRegistry(t, ts.URL), "")
	_, ferr := c.Fetch(models.Tracker{URL: ts.URL, Type: "gazelle_games", APIKey: "sekrit"})
	if ferr == nil || ferr.Kind != "parse_error" {
		t.Fatalf("Fetch error = %v, want a parse_error", ferr)
	}
	msg := ferr.Error()
	if !strings.Contains(msg, "body shape") || strings.Contains(msg, "alice") {
		t.Errorf("error = %q, want the body's shape without its values", msg)
	}
}

func TestFetchGazelleGamesMergesAccountEndpoints(t *testing.T) {
	seen := map[string]int{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-API-Key"); got != "sekrit" {
			t.Errorf("X-API-Key = %q, want API key", got)
		}
		if got := r.Header.Get("Authorization"); got != "" {
			t.Errorf("Authorization = %q, want empty", got)
		}
		request := r.URL.Query().Get("request")
		seen[request]++
		w.Header().Set("Content-Type", "application/json")
		switch request {
		case "quick_user":
			fmt.Fprint(w, `{"status":"success","response":{
				"username":"player","id":24,
				"userstats":{"uploaded":4398046511104,"downloaded":1099511627776,"ratio":4,"requiredratio":0.6,"class":"Legendary Gamer"}
			}}`)
		case "user_stats_ratio":
			fmt.Fprint(w, `{"status":"success","response":{
				"uploaded":4398046511104,"downloaded":1099511627776,"ratio":4,
				"buffer":3298534883328,"disposable":3848290697216,"reqratio":0.6
			}}`)
		case "user":
			if got := r.URL.Query().Get("id"); got != "24" {
				t.Errorf("user id = %q, want 24", got)
			}
			fmt.Fprint(w, `{"status":"success","response":{
				"username":"player",
				"stats":{"joinedDate":"2025-01-02 03:04:05","ratio":"4.0","requiredRatio":0.6,"shareScore":1.25,"gold":1000},
				"personal":{"class":"Legendary Gamer","hnrs":null,"warned":false,"invites":2},
				"community":{"hourlyGold":2.5,"actualPosts":0,"ircActualLines":14,"seeding":20,"leeching":null,"snatched":100,"uniqueSnatched":90,"seedSize":34359738368},
				"achievements":{"userLevel":"Legendary Gamer","nextLevel":"Master Gamer","totalPoints":3000,"pointsToNextLvl":1200}
			}}`)
		default:
			http.Error(w, "unexpected request", http.StatusBadRequest)
		}
	}))
	defer ts.Close()

	c := NewClient(gazelleGamesRegistry(t, ts.URL), "")
	data, ferr := c.Fetch(models.Tracker{URL: ts.URL, Type: "gazelle_games", APIKey: "sekrit"})
	if ferr != nil {
		t.Fatalf("Fetch: %v", ferr)
	}
	want := map[string]any{
		"username": "player", "user_id": "24", "group": "Legendary Gamer",
		"uploaded": "4.00 TiB", "downloaded": "1.00 TiB", "buffer": "3.00 TiB",
		"ratio": 4.0, "required_ratio": 0.6,
		"disposable": "3.50 TiB", "join_date": "2025-01-02",
		"bonus_points": 1000.0, "share_score": 1.25, "invites": 2,
		"warnings": 0, "seeding": 20, "snatched": 100,
		"unique_snatched": 90, "seed_size": "32.00 GiB",
		"hourly_gold": 2.5, "forum_posts": 0, "irc_lines": 14,
		"achievement_points": 3000, "points_to_next_level": 1200,
		"next_group": "Master Gamer",
	}
	for key, expected := range want {
		if got := data[key]; got != expected {
			t.Errorf("%s = %#v, want %#v", key, got, expected)
		}
	}
	if _, ok := data["hit_and_runs"]; ok {
		t.Errorf("hit_and_runs should be omitted when API returns null: %+v", data)
	}
	if _, ok := data["leeching"]; ok {
		t.Errorf("leeching should be omitted when API returns null: %+v", data)
	}
	for _, request := range []string{"quick_user", "user_stats_ratio", "user"} {
		if seen[request] != 1 {
			t.Errorf("%s calls = %d, want 1", request, seen[request])
		}
	}
}

// TestFetchGazelleGamesToleratesUserEndpointFailure mirrors
// fetchGazelleJSON's community_stats resilience: quick_user and
// user_stats_ratio already carry the core uploaded/downloaded/ratio numbers,
// so a broken/unsupported "user" endpoint (join date, gold, achievements,
// HNRs/invites) must not fail the whole fetch.
func TestFetchGazelleGamesToleratesUserEndpointFailure(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request := r.URL.Query().Get("request")
		w.Header().Set("Content-Type", "application/json")
		switch request {
		case "quick_user":
			fmt.Fprint(w, `{"status":"success","response":{
				"username":"player","id":24,
				"userstats":{"uploaded":4398046511104,"downloaded":1099511627776,"ratio":4,"requiredratio":0.6,"class":"Legendary Gamer"}
			}}`)
		case "user_stats_ratio":
			fmt.Fprint(w, `{"status":"success","response":{
				"uploaded":4398046511104,"downloaded":1099511627776,"ratio":4,
				"buffer":3298534883328,"disposable":3848290697216,"reqratio":0.6
			}}`)
		case "user":
			http.Error(w, "internal error", http.StatusInternalServerError)
		default:
			http.Error(w, "unexpected request", http.StatusBadRequest)
		}
	}))
	defer ts.Close()

	c := NewClient(gazelleGamesRegistry(t, ts.URL), "")
	data, ferr := c.Fetch(models.Tracker{URL: ts.URL, Type: "gazelle_games", APIKey: "sekrit"})
	if ferr != nil {
		t.Fatalf("Fetch: %v, want success despite user endpoint failure", ferr)
	}
	want := map[string]any{
		"username": "player", "user_id": "24", "group": "Legendary Gamer",
		"uploaded": "4.00 TiB", "downloaded": "1.00 TiB", "buffer": "3.00 TiB",
		"ratio": 4.0, "required_ratio": 0.6, "join_date": "",
	}
	for key, expected := range want {
		if got := data[key]; got != expected {
			t.Errorf("%s = %#v, want %#v", key, got, expected)
		}
	}
	if _, ok := data["invites"]; ok {
		t.Errorf("invites should be absent when user endpoint fails: %+v", data)
	}
}

func TestFetchGazelleGamesRejectsFailureEnvelope(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"status":"failure","error":"User permission required"}`)
	}))
	defer ts.Close()

	c := NewClient(gazelleGamesRegistry(t, ts.URL), "")
	_, ferr := c.Fetch(models.Tracker{URL: ts.URL, Type: "gazelle_games", APIKey: "sekrit"})
	if ferr == nil || ferr.Kind != "api_error" {
		t.Fatalf("Fetch error = %v, want api_error", ferr)
	}
	if ferr.Err == nil || ferr.Err.Error() != "User permission required" {
		t.Fatalf("Fetch error detail = %v, want API message", ferr.Err)
	}
}

// hunoProfile is the documented HUNO GET /api/profile response shape —
// a {success, data} envelope with per-bracket seed-division counts.
const hunoProfile = `{
  "success": true,
  "data": {
    "username": "hawke",
    "group": "Targaryen",
    "member_since": "2022-01-01T00:00:00+00:00",
    "uploaded": 1099511627776,
    "downloaded": 549755813888,
    "ratio": %s,
    "buffer": 549755813888,
    "hunos": 1500,
    "active_seeds": 42,
    "active_leeches": 3,
    "hit_and_runs": 0,
    "seed_divisions": {
      "vanguard": 10, "squire": 25, "knight": 50,
      "champion": 100, "legend": 5, "guardian": 3
    },
    "warnings": 0,
    "can_upload": true
  },
  "message": "ok"
}`

// customRegistry writes a minimal defs dir (custom type + one tracker def
// pointing at baseURL with the HUNO api block) and loads a Registry from it.
func customRegistry(t *testing.T, baseURL string) *defs.Registry {
	t.Helper()
	dir := t.TempDir()
	for _, sub := range []string{"types", "trackers"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	typeJSON := `{"schema_version":1,"key":"custom","label":"Custom API",
		"api":{"kind":"custom","required_fields":["join_date"]},
		"scrape":{"skip_html_scrape":true}}`
	trackerJSON := fmt.Sprintf(`{
		"schema_version":1,"key":"huno","name":"Hawke-uno","abbr":"HUNO",
		"url":%q,"type":"custom",
		"api":{
			"path":"/api/profile","auth_method":"api_key_header",
			"field_map":{
				"data.username":"username","data.group":"group",
				"data.member_since":"join_date","data.ratio":"ratio",
				"data.hunos":"bonus_points","data.active_seeds":"seeding",
				"data.active_leeches":"leeching","data.hit_and_runs":"hit_and_runs",
				"data.warnings":"warnings",
				"data.seed_divisions.vanguard":"vanguard_seeds",
				"data.seed_divisions.squire":"squire_seeds",
				"data.seed_divisions.knight":"knight_seeds",
				"data.seed_divisions.champion":"champion_seeds",
				"data.seed_divisions.guardian":"guardian_seeds",
				"data.seed_divisions.legend":"legend_seeds"
			},
			"byte_fields":{
				"data.uploaded":"uploaded","data.downloaded":"downloaded",
				"data.buffer":"buffer"
			}
		}
	}`, baseURL)
	if err := os.WriteFile(filepath.Join(dir, "types", "custom.json"), []byte(typeJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "trackers", "huno.json"), []byte(trackerJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := defs.Load(dir)
	if err != nil {
		t.Fatalf("defs.Load: %v", err)
	}
	return reg
}

func nebulanceRegistry(t *testing.T, baseURL string) *defs.Registry {
	t.Helper()
	dir := t.TempDir()
	for _, sub := range []string{"types", "trackers"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	typeJSON := `{"schema_version":1,"key":"custom","label":"Custom API",
		"api":{"kind":"custom","required_fields":["username"]},
		"scrape":{"skip_html_scrape":true}}`
	trackerJSON := fmt.Sprintf(`{
		"schema_version":1,"key":"nebulance","name":"Nebulance","abbr":"NBL",
		"url":%q,"type":"custom",
		"api":{
			"path":"/api.php?action=user&method=getuserinfo&type=username&user={username}",
			"auth_method":"api_key_query","api_key_param":"api_key",
			"success_field":"status","success_value":"success",
			"field_map":{
				"response.Username":"username","response.Class":"group",
				"response.JoinDate":"join_date","response.SeedCount":"seeding",
				"response.HnR":"hit_and_runs","response.Invites":"invites",
				"response.Grabbed":"grabbed","response.Snatched":"snatched",
				"response.ForumPosts":"forum_posts"
			},
			"byte_fields":{
				"response.Uploaded":"uploaded","response.Downloaded":"downloaded"
			},
			"buffer_from_bytes":true,"ratio_from_bytes":true
		}
	}`, baseURL)
	if err := os.WriteFile(filepath.Join(dir, "types", "custom.json"), []byte(typeJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "trackers", "nebulance.json"), []byte(trackerJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := defs.Load(dir)
	if err != nil {
		t.Fatalf("defs.Load: %v", err)
	}
	return reg
}

func TestFetchCustomInterpolatesUsernameInQuery(t *testing.T) {
	var gotQuery string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query().Get("user")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"status":"success","response":{"Username":"Star Buck"}}`)
	}))
	defer ts.Close()

	c := NewClient(nebulanceRegistry(t, ts.URL), "")
	data, ferr := c.Fetch(models.Tracker{
		URL: ts.URL, Type: "custom", APIKey: "sekrit", Username: "Star Buck",
	})
	if ferr != nil {
		t.Fatalf("Fetch: %v", ferr)
	}
	if gotQuery != "Star Buck" {
		t.Errorf("user query = %q, want %q", gotQuery, "Star Buck")
	}
	if got := data["username"]; got != "Star Buck" {
		t.Errorf("username = %#v, want %q", got, "Star Buck")
	}
}

func TestFetchCustomRejectsErrorEnvelope(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"error":"API key lacks user permission"}`)
	}))
	defer ts.Close()

	c := NewClient(nebulanceRegistry(t, ts.URL), "")
	_, ferr := c.Fetch(models.Tracker{
		URL: ts.URL, Type: "custom", APIKey: "sekrit", Username: "Starbuck",
	})
	if ferr == nil {
		t.Fatal("Fetch succeeded, want api_error")
	}
	if ferr.Kind != "api_error" {
		t.Fatalf("error kind = %q, want api_error", ferr.Kind)
	}
	if ferr.Err == nil || ferr.Err.Error() != "API key lacks user permission" {
		t.Errorf("error = %v, want API response message", ferr.Err)
	}
}

func TestFetchCustomRejectsUnsuccessfulEnvelope(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"status":"failed","response":{}}`)
	}))
	defer ts.Close()

	c := NewClient(nebulanceRegistry(t, ts.URL), "")
	_, ferr := c.Fetch(models.Tracker{
		URL: ts.URL, Type: "custom", APIKey: "sekrit", Username: "Starbuck",
	})
	if ferr == nil || ferr.Kind != "api_error" {
		t.Fatalf("Fetch error = %v, want api_error", ferr)
	}
}

func TestFetchCustomNebulanceShape(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("api_key"); got != "sekrit" {
			t.Errorf("api_key query = %q, want sekrit", got)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{
			"status":"success",
			"response":{
				"Username":"testuser","Uploaded":300,"Downloaded":100,
				"SeedCount":92,"HnR":0,"Invites":1,"Class":"Flattop",
				"JoinDate":"2025-01-02 03:04:05","Grabbed":12,
				"Snatched":34,"ForumPosts":7
			}
		}`)
	}))
	defer ts.Close()

	c := NewClient(nebulanceRegistry(t, ts.URL), "")
	data, ferr := c.Fetch(models.Tracker{
		URL: ts.URL, Type: "custom", APIKey: "sekrit", Username: "testuser",
	})
	if ferr != nil {
		t.Fatalf("Fetch: %v", ferr)
	}
	want := map[string]any{
		"username": "testuser", "group": "Flattop", "join_date": "2025-01-02",
		"uploaded": "300 B", "downloaded": "100 B", "buffer": "200 B",
		"ratio": 3.0, "seeding": 92, "hit_and_runs": 0, "invites": 1,
		"grabbed": 12, "snatched": 34, "forum_posts": 7,
	}
	for key, expected := range want {
		if got := data[key]; got != expected {
			t.Errorf("%s = %#v, want %#v", key, got, expected)
		}
	}
}

// TestFetchCustomHUNOShape exercises the custom fetcher against the HUNO
// /api/profile envelope: Bearer auth, dot-path field mapping into a nested
// envelope, byte-field conversion, seed-division counts, and the string
// normalisations (ISO join_date → date only).
func TestFetchCustomHUNOShape(t *testing.T) {
	var gotAuth string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/profile" {
			http.NotFound(w, r)
			return
		}
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, hunoProfile, "2.0")
	}))
	defer ts.Close()

	c := NewClient(customRegistry(t, ts.URL), "")
	data, ferr := c.Fetch(models.Tracker{URL: ts.URL, Type: "custom", APIKey: "sekrit"})
	if ferr != nil {
		t.Fatalf("Fetch: %v", ferr)
	}
	if gotAuth != "Bearer sekrit" {
		t.Errorf("auth header = %q, want Bearer token", gotAuth)
	}

	want := map[string]any{
		"username":       "hawke",
		"group":          "Targaryen",
		"join_date":      "2022-01-01", // ISO datetime trimmed to date
		"uploaded":       "1.00 TiB",
		"downloaded":     "512.00 GiB",
		"buffer":         "512.00 GiB",
		"ratio":          2.0,
		"bonus_points":   1500.0,
		"seeding":        42,
		"leeching":       3,
		"hit_and_runs":   0,
		"warnings":       0,
		"vanguard_seeds": 10,
		"squire_seeds":   25,
		"knight_seeds":   50,
		"champion_seeds": 100,
		"guardian_seeds": 3,
		"legend_seeds":   5,
	}
	for k, w := range want {
		if got, ok := data[k]; !ok {
			t.Errorf("missing field %q", k)
		} else if got != w {
			t.Errorf("%s = %#v, want %#v", k, got, w)
		}
	}
}

// retroflixMe is the documented RetroFlix GET /api/me response shape — a flat
// object with a numeric membership "class", byte up/down, an unread PM count,
// and a stringy seed_bonus.
const retroflixMe = `{
  "ratio": 7.00,
  "unread_private_message_count": %s,
  "id": 1001,
  "username": "TestUser",
  "email": "user@example.com",
  "created_at": "2026-02-01T00:00:00+00:00",
  "class": 3,
  "uploaded": 1099511627776,
  "downloaded": 161061273600,
  "seed_time": 250000000,
  "leech_time": 723055,
  "snatched_count": 20,
  "average_seed_time": 8000000,
  "hit_and_run_count": 0,
  "title": "",
  "invites": 3,
  "seed_bonus": "170000.0"
}`

// retroflixRegistry writes a custom type + a RetroFlix tracker def exercising
// the class_map, bool_fields, byte_fields and buffer_from_bytes mechanisms.
func retroflixRegistry(t *testing.T, baseURL string) *defs.Registry {
	t.Helper()
	dir := t.TempDir()
	for _, sub := range []string{"types", "trackers"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	typeJSON := `{"schema_version":1,"key":"custom","label":"Custom API",
		"api":{"kind":"custom","required_fields":["join_date"]},
		"scrape":{"skip_html_scrape":true}}`
	trackerJSON := fmt.Sprintf(`{
		"schema_version":1,"key":"retroflix","name":"RetroFlix","abbr":"RF",
		"url":%q,"type":"custom",
		"api":{
			"path":"/api/me","auth_method":"api_key_header",
			"field_map":{
				"username":"username","id":"user_id","ratio":"ratio",
				"created_at":"join_date","seed_bonus":"bonus_points",
				"snatched_count":"snatched","average_seed_time":"avg_seed_time",
				"seed_time":"total_seedtime","hit_and_run_count":"hit_and_runs",
				"invites":"invites"
			},
			"byte_fields":{"uploaded":"uploaded","downloaded":"downloaded"},
			"buffer_from_bytes":true,
			"bool_fields":{"unread_private_message_count":"unread_mail"},
			"class_field":"class",
			"class_map":{"2":"Movie Lover","3":"Cinema Addicted","4":"Film Critic"}
		}
	}`, baseURL)
	if err := os.WriteFile(filepath.Join(dir, "types", "custom.json"), []byte(typeJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "trackers", "retroflix.json"), []byte(trackerJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := defs.Load(dir)
	if err != nil {
		t.Fatalf("defs.Load: %v", err)
	}
	return reg
}

// TestFetchCustomRetroflix exercises the RetroFlix /api/me shape: Bearer auth,
// numeric class → group name (class_map), unread count → unread_mail flag
// (bool_fields), byte → size + computed buffer, and ISO join_date trimming.
func TestFetchCustomRetroflix(t *testing.T) {
	var gotAuth string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/me" {
			http.NotFound(w, r)
			return
		}
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, retroflixMe, "2") // 2 unread PMs → unread_mail "true"
	}))
	defer ts.Close()

	c := NewClient(retroflixRegistry(t, ts.URL), "")
	data, ferr := c.Fetch(models.Tracker{URL: ts.URL, Type: "custom", APIKey: "sekrit"})
	if ferr != nil {
		t.Fatalf("Fetch: %v", ferr)
	}
	if gotAuth != "Bearer sekrit" {
		t.Errorf("auth header = %q, want Bearer token", gotAuth)
	}
	want := map[string]any{
		"username":       "TestUser",
		"group":          "Cinema Addicted", // class 3 via class_map
		"unread_mail":    "true",            // count 2 → truthy
		"join_date":      "2026-02-01",      // ISO trimmed
		"uploaded":       "1.00 TiB",
		"downloaded":     "150.00 GiB",
		"buffer":         "874.00 GiB", // uploaded − downloaded
		"ratio":          7.00,
		"bonus_points":   "170000.0",
		"snatched":       20,
		"hit_and_runs":   0,
		"invites":        3,
		"avg_seed_time":  8000000,
		"total_seedtime": 250000000,
	}
	for k, w := range want {
		if got, ok := data[k]; !ok {
			t.Errorf("missing field %q", k)
		} else if got != w {
			t.Errorf("%s = %#v, want %#v", k, got, w)
		}
	}
}

// TestFetchCustomRetroflixNoUnread: a zero unread count → unread_mail "false".
func TestFetchCustomRetroflixNoUnread(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, retroflixMe, "0")
	}))
	defer ts.Close()

	c := NewClient(retroflixRegistry(t, ts.URL), "")
	data, ferr := c.Fetch(models.Tracker{URL: ts.URL, Type: "custom", APIKey: "sekrit"})
	if ferr != nil {
		t.Fatalf("Fetch: %v", ferr)
	}
	if got := data["unread_mail"]; got != "false" {
		t.Errorf("unread_mail = %#v, want \"false\"", got)
	}
}

// ── Custom: MAM (query-param auth, notifications alongside seeding counts) ───

// mamLoad is MAM's jsonLoad.php response for "?snatch_summary&notif=true" —
// the seeding summary and the notification block in ONE payload. Trimmed to the
// fields the def maps, but the shapes are verbatim, including the nulls MAM
// sends for the size of an empty bucket. The seeding buckets sit inside a
// "snatch_summary" object, not at the top level.
const mamLoad = `{
  "classname": "VIP",
  "downloaded_bytes": 4045526259,
  "notifs": {
    "pms": %s,
    "iCloudRelay": false,
    "aboutToDropClient": 2,
    "tickets": 1,
    "waiting_tickets": 0,
    "requests": 5,
    "topics": 7
  },
  "ratio": 117.3,
  "seedbonus": 17330,
  "snatch_summary": {
    "connectable": "yes",
    "inactHnr":  {"name": "Not Seeding - H&R - Not Yet Satisfied", "count": 3, "size": null},
    "inactSat":  {"name": "Not Seeding - Satisfied", "count": 0, "size": null},
    "leeching":  {"name": "Leeching Torrents", "count": 4, "size": null},
    "reseed":    {"name": "Reseed requests", "count": 0},
    "sSat":      {"name": "Seeding - Satisfied", "count": 114, "size": 151033647714},
    "seedHnr":   {"name": "Seeding - H&R - Not Yet Satisfied", "count": 0, "size": null},
    "seedUnsat": {"name": "Seeding - Not Yet Satisfied", "count": 0, "size": null}
  },
  "uid": 12345,
  "uploaded_bytes": 474683379435,
  "username": "alice",
  "vip_until": "2026-08-19 21:18:17",
  "wedges": 106
}`

// mamRegistry loads the REAL shipped MAM definition rather than a copy, with
// only its URL redirected at the test server. The def is the thing under test
// here — a transcription slip in its field paths is exactly the bug this
// catches, and a hand-written copy would reproduce the slip instead.
func mamRegistry(t *testing.T, baseURL string) *defs.Registry {
	t.Helper()
	dir := t.TempDir()
	for _, sub := range []string{"types", "trackers"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []struct{ src, dst string }{
		{"../../defs/types/custom.json", "types/custom.json"},
		{"../../defs/trackers/mam.json", "trackers/mam.json"},
	} {
		body, err := os.ReadFile(f.src)
		if err != nil {
			t.Fatal(err)
		}
		if f.dst == "trackers/mam.json" {
			var def map[string]any
			if err := json.Unmarshal(body, &def); err != nil {
				t.Fatal(err)
			}
			def["url"] = baseURL
			if body, err = json.Marshal(def); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, f.dst), body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	reg, err := defs.Load(dir)
	if err != nil {
		t.Fatalf("defs.Load: %v", err)
	}
	return reg
}

// mamServer serves jsonLoad.php, recording the query it was asked for and
// rejecting an unauthenticated call the way MAM does.
func mamServer(t *testing.T, pms string) (*httptest.Server, *string) {
	t.Helper()
	var query string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		if r.URL.Path != "/jsonLoad.php" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("mam_id") == "" {
			http.Error(w, "no session", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, mamLoad, pms)
	}))
	return ts, &query
}

// TestFetchCustomMAM covers the shipped MAM def end to end: the mam_id session
// travels as a query param, and one request yields both the seeding summary and
// the notification block — the unread-mail flag among them. MAM answers
// jsonLoad.php differently per view (?snatch_summary vs ?notif=true) and
// asking for both together is what makes the flag free, so the query itself is
// asserted: dropping either param silently costs a whole half of the response.
func TestFetchCustomMAM(t *testing.T) {
	ts, query := mamServer(t, "3")
	defer ts.Close()

	c := NewClient(mamRegistry(t, ts.URL), "")
	data, ferr := c.Fetch(models.Tracker{URL: ts.URL, Type: "custom", APIKey: "sekrit"})
	if ferr != nil {
		t.Fatalf("Fetch: %v", ferr)
	}
	for _, want := range []string{"mam_id=sekrit", "snatch_summary", "notif=true"} {
		if !strings.Contains(*query, want) {
			t.Errorf("query %q is missing %q", *query, want)
		}
	}
	want := map[string]any{
		// Notifications.
		"unread_mail":            "true", // 3 unread PMs → truthy flag
		"open_tickets":           1,
		"tickets_awaiting_reply": 0,
		"request_notifications":  5,
		"topic_notifications":    7,
		"about_to_drop_client":   2,
		// Seeding summary, from the same payload.
		"username":     "alice",
		"group":        "VIP",
		"seeding":      114, // sSat + seedHnr + seedUnsat
		"seed_size":    "140.66 GiB",
		"hit_and_runs": 3,
		"leeching":     4,
		"fl_tokens":    106.0,
		"ratio":        117.3,
		"uploaded":     "442.08 GiB",
		"downloaded":   "3.77 GiB",
		"buffer":       "438.32 GiB",
	}
	for k, w := range want {
		if got, ok := data[k]; !ok {
			t.Errorf("missing field %q", k)
		} else if got != w {
			t.Errorf("%s = %#v, want %#v", k, got, w)
		}
	}
}

// TestFetchCustomMAMNoUnread: an empty inbox must yield an explicit "false",
// not a missing field. "No mail" is an answer, and the envelope icon depends on
// being able to tell it from "we don't know".
func TestFetchCustomMAMNoUnread(t *testing.T) {
	ts, _ := mamServer(t, "0")
	defer ts.Close()

	c := NewClient(mamRegistry(t, ts.URL), "")
	data, ferr := c.Fetch(models.Tracker{URL: ts.URL, Type: "custom", APIKey: "sekrit"})
	if ferr != nil {
		t.Fatalf("Fetch: %v", ferr)
	}
	if got := data["unread_mail"]; got != "false" {
		t.Errorf("unread_mail = %#v, want \"false\"", got)
	}
}

// TestFetchCustomInfRatio: HUNO returns ratio as the string "Inf" when
// downloaded is 0 — it must be normalised to "Infinity" (which the frontend
// parses to a real Infinity and renders as ∞).
func TestFetchCustomInfRatio(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, hunoProfile, `"Inf"`)
	}))
	defer ts.Close()

	c := NewClient(customRegistry(t, ts.URL), "")
	data, ferr := c.Fetch(models.Tracker{URL: ts.URL, Type: "custom", APIKey: "sekrit"})
	if ferr != nil {
		t.Fatalf("Fetch: %v", ferr)
	}
	if got := data["ratio"]; got != "Infinity" {
		t.Errorf("ratio = %#v, want \"Infinity\"", got)
	}
}

// speedappMe is the documented SpeedApp GET /api/me response shape — a flat
// object like RetroFlix's but with NO ratio field (only raw transfer bytes),
// so ratio_from_bytes must derive it. uploaded/downloaded are printf slots.
const speedappMe = `{
  "id": 1002,
  "username": "TestUser",
  "email": "user@example.com",
  "created_at": "2026-07-01T00:00:00+00:00",
  "class": 0,
  "uploaded": %d,
  "downloaded": %d,
  "title": "",
  "is_donor": false,
  "warned": false,
  "invites": 0,
  "hit_and_run_count": 0,
  "snatch_count": 2,
  "need_seed": 1,
  "average_seed_time": 8640,
  "free_leech_tokens": 3,
  "double_upload_tokens": 1,
  "seeding_count": 119,
  "seeding_size": 53687091200,
  "credits": 15.76,
  "unread_notification_count": 0,
  "unread_private_message_count": 3
}`

// speedappRegistry writes a custom type + a SpeedApp tracker def exercising
// ratio_from_bytes alongside buffer_from_bytes.
func speedappRegistry(t *testing.T, baseURL string) *defs.Registry {
	t.Helper()
	dir := t.TempDir()
	for _, sub := range []string{"types", "trackers"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	typeJSON := `{"schema_version":1,"key":"custom","label":"Custom API",
		"api":{"kind":"custom","required_fields":["join_date"]},
		"scrape":{"skip_html_scrape":true}}`
	trackerJSON := fmt.Sprintf(`{
		"schema_version":1,"key":"speedapp","name":"SpeedApp","abbr":"SP",
		"url":%q,"type":"custom",
		"api":{
			"path":"/api/me","auth_method":"api_key_header",
			"field_map":{
				"username":"username","id":"user_id","created_at":"join_date",
				"snatch_count":"snatched","hit_and_run_count":"hit_and_runs",
				"average_seed_time":"avg_seed_time","invites":"invites",
				"seeding_count":"seeding","credits":"bonus_points",
				"free_leech_tokens":"fl_tokens","need_seed":"need_seed"
			},
			"byte_fields":{"uploaded":"uploaded","downloaded":"downloaded","seeding_size":"seed_size"},
			"bool_fields":{"unread_private_message_count":"unread_mail","unread_notification_count":"unread_notifications"},
			"buffer_from_bytes":true,
			"ratio_from_bytes":true
		}
	}`, baseURL)
	if err := os.WriteFile(filepath.Join(dir, "types", "custom.json"), []byte(typeJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "trackers", "speedapp.json"), []byte(trackerJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := defs.Load(dir)
	if err != nil {
		t.Fatalf("defs.Load: %v", err)
	}
	return reg
}

// fetchSpeedapp serves speedappMe with the given transfer bytes and fetches it.
func fetchSpeedapp(t *testing.T, up, down int64) map[string]any {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, speedappMe, up, down)
	}))
	defer ts.Close()

	c := NewClient(speedappRegistry(t, ts.URL), "")
	data, ferr := c.Fetch(models.Tracker{URL: ts.URL, Type: "custom", APIKey: "sekrit"})
	if ferr != nil {
		t.Fatalf("Fetch: %v", ferr)
	}
	return data
}

// TestDerivedStatsNeedBothCounts: without a real download count there is no
// ratio or buffer to work out, not an infinite one and the whole upload.
func TestDerivedStatsNeedBothCounts(t *testing.T) {
	for _, tc := range []struct {
		name, body    string
		ratio, buffer any
	}{
		{"both counts", `{"up":2147483648,"down":1073741824}`, 2.0, "1.00 GiB"},
		{"counts as text", `{"up":"2,147,483,648","down":"1073741824"}`, 2.0, "1.00 GiB"},
		{"nothing downloaded", `{"up":1073741824,"down":0}`, "Infinity", "1.00 GiB"},
		{"no download count", `{"up":1073741824}`, nil, nil},
		{"a null download count", `{"up":1073741824,"down":null}`, nil, nil},
		{"a download count that isn't one", `{"up":1073741824,"down":"N/A"}`, nil, nil},
		{"an object for a download count", `{"up":1073741824,"down":{}}`, nil, nil},
		{"no upload count", `{"down":1073741824}`, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, tc.body)
			}))
			defer ts.Close()
			dir := t.TempDir()
			for file, body := range map[string]string{
				"types/custom.json": `{"schema_version":1,"key":"custom","label":"Custom API","api":{"kind":"custom"}}`,
				"trackers/madeup.json": fmt.Sprintf(`{"schema_version":1,"key":"madeup","name":"Made Up","abbr":"MU",
					"url":%q,"type":"custom","api":{"path":"/me","auth_method":"api_key_header",
					"byte_fields":{"up":"uploaded","down":"downloaded"},
					"ratio_from_bytes":true,"buffer_from_bytes":true}}`, ts.URL),
			} {
				p := filepath.Join(dir, file)
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			reg, err := defs.Load(dir)
			if err != nil {
				t.Fatal(err)
			}
			data, ferr := NewClient(reg, "").Fetch(models.Tracker{URL: ts.URL, Type: "custom", APIKey: "sample-key"})
			if ferr != nil {
				t.Fatalf("Fetch: %v", ferr)
			}
			if data["ratio"] != tc.ratio || data["buffer"] != tc.buffer {
				t.Errorf("ratio %v, buffer %v; want %v, %v", data["ratio"], data["buffer"], tc.ratio, tc.buffer)
			}
			if _, ok := data["downloaded"]; ok && strings.Contains(tc.name, "download count") {
				t.Errorf("downloaded = %v, want none", data["downloaded"])
			}
		})
	}
}

// TestFetchCustomBufferFillsOnly: buffer_from_bytes fills in a buffer the API
// doesn't report. One it does report wins, and what the reply leaves out gives
// no value, rather than one of 0.
func TestFetchCustomBufferFillsOnly(t *testing.T) {
	const gib = 1 << 30
	for name, tc := range map[string]struct {
		reply         string
		want, seeding any
	}{
		"not reported":       {fmt.Sprintf(`{"up":%d,"down":%d}`, 5*gib, 2*gib), "3.00 GiB", nil},
		"reported":           {fmt.Sprintf(`{"up":%d,"down":%d,"bonus":{"a":%d}}`, 5*gib, 2*gib, 10*gib), "10.00 GiB", nil},
		"reported as 0":      {fmt.Sprintf(`{"up":%d,"down":%d,"bonus":{"a":0,"b":0},"hd":0}`, 5*gib, 2*gib), "0.00 B", 0},
		"no transfer counts": {`{"name":"alice"}`, nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, tc.reply)
			}))
			defer ts.Close()
			dir := t.TempDir()
			for file, body := range map[string]string{
				"types/custom.json": `{"schema_version":1,"key":"custom","label":"Custom API","api":{"kind":"custom"}}`,
				"trackers/madeup.json": fmt.Sprintf(`{"schema_version":1,"key":"madeup","name":"Made Up","abbr":"MU",
					"url":%q,"type":"custom","api":{"path":"/me","auth_method":"api_key_header",
					"field_map":{"name":"username"},
					"byte_fields":{"up":"uploaded","down":"downloaded"},
					"sum_fields":{"seeding":["hd","sd"]},
					"sum_bytes_fields":{"buffer":["bonus.a","bonus.b"]},
					"buffer_from_bytes":true}}`, ts.URL),
			} {
				p := filepath.Join(dir, file)
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			reg, err := defs.Load(dir)
			if err != nil {
				t.Fatal(err)
			}
			data, ferr := NewClient(reg, "").Fetch(models.Tracker{URL: ts.URL, Type: "custom", APIKey: "k"})
			if ferr != nil {
				t.Fatalf("Fetch: %v", ferr)
			}
			if got := data["buffer"]; got != tc.want {
				t.Errorf("buffer = %v, want %v", got, tc.want)
			}
			if got := data["seeding"]; got != tc.seeding {
				t.Errorf("seeding = %v, want %v", got, tc.seeding)
			}
		})
	}
}

// TestFetchCustomRatioFromBytes: an API with raw transfer bytes and no ratio
// field gets ratio = uploaded/downloaded computed by the fetcher.
func TestFetchCustomRatioFromBytes(t *testing.T) {
	data := fetchSpeedapp(t, 53687091200, 10737418240) // 50 GiB / 10 GiB
	want := map[string]any{
		"uploaded":      "50.00 GiB",
		"downloaded":    "10.00 GiB",
		"buffer":        "40.00 GiB",
		"ratio":         5.0,
		"join_date":     "2026-07-01", // ISO trimmed
		"snatched":      2,
		"need_seed":     1,
		"avg_seed_time": 8640,
		"fl_tokens":     3.0,
	}
	for k, w := range want {
		if got, ok := data[k]; !ok {
			t.Errorf("missing field %q", k)
		} else if got != w {
			t.Errorf("%s = %#v, want %#v", k, got, w)
		}
	}
}

// TestFetchCustomSpeedappExtendedFields: the fields SpeedApp's /api/me added —
// seeding size (bytes → size), seeding count, credits (→ bonus_points), and the
// two unread counts (→ mail/notification flags) — map to their canonical names.
func TestFetchCustomSpeedappExtendedFields(t *testing.T) {
	data := fetchSpeedapp(t, 53687091200, 10737418240)
	want := map[string]any{
		"seed_size":            "50.00 GiB", // seeding_size bytes → size
		"seeding":              119,         // seeding_count → seeding
		"bonus_points":         15.76,       // credits → bonus_points (stays float)
		"unread_mail":          "true",      // count 3 → truthy flag
		"unread_notifications": "false",     // count 0 → falsy flag
	}
	for k, w := range want {
		if got, ok := data[k]; !ok {
			t.Errorf("missing field %q", k)
		} else if got != w {
			t.Errorf("%s = %#v, want %#v", k, got, w)
		}
	}
}

// TestFetchCustomRatioFromBytesInf: uploads but nothing downloaded → "Infinity"
// (the frontend renders ∞), matching how trackers report an undivided ratio.
func TestFetchCustomRatioFromBytesInf(t *testing.T) {
	data := fetchSpeedapp(t, 53687091200, 0)
	if got := data["ratio"]; got != "Infinity" {
		t.Errorf("ratio = %#v, want \"Infinity\"", got)
	}
}

// TestFetchCustomRatioFromBytesNoData: a 0/0 account has no meaningful ratio —
// the field must be absent (renders as an em dash), not 0 or ∞.
func TestFetchCustomRatioFromBytesNoData(t *testing.T) {
	data := fetchSpeedapp(t, 0, 0)
	if got, ok := data["ratio"]; ok {
		t.Errorf("ratio = %#v, want absent", got)
	}
}

// unit3dRegistry writes a minimal defs dir for the stock UNIT3D type (no
// custom api block, so the unit3d fetcher handles it) plus one tracker on
// baseURL. Mirrors customRegistry above.
func unit3dRegistry(t *testing.T, baseURL string) *defs.Registry {
	t.Helper()
	dir := t.TempDir()
	for _, sub := range []string{"types", "trackers"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	typeJSON := `{"schema_version":1,"key":"unit3d","label":"Unit3D",
		"api":{"kind":"unit3d"},
		"api_field_map":{"seedbonus":"bonus_points"}}`
	trackerJSON := fmt.Sprintf(`{"schema_version":1,"key":"u3d","name":"Test U3D",
		"abbr":"U3D","url":%q,"type":"unit3d"}`, baseURL)
	if err := os.WriteFile(filepath.Join(dir, "types", "unit3d.json"), []byte(typeJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "trackers", "u3d.json"), []byte(trackerJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := defs.Load(dir)
	if err != nil {
		t.Fatalf("defs.Load: %v", err)
	}
	return reg
}

func fetchUnit3DBody(t *testing.T, body string) map[string]any {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/user" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, body)
	}))
	defer ts.Close()

	c := NewClient(unit3dRegistry(t, ts.URL), "")
	data, ferr := c.Fetch(models.Tracker{URL: ts.URL, Type: "unit3d", APIKey: "sekrit"})
	if ferr != nil {
		t.Fatalf("Fetch: %v", ferr)
	}
	return data
}

// TestFetchUnit3DConvertsCoreBytes: a stock UNIT3D install returns the core
// stats as raw byte counts. They must reach the UI as size strings — before
// this conversion existed they arrived as bare numbers and were read as
// though they were already GiB, so a 1 TiB upload displayed as a nonsense
// figure. Non-byte numerics alongside them must be left alone.
func TestFetchUnit3DConvertsCoreBytes(t *testing.T) {
	data := fetchUnit3DBody(t, `{
		"username":"stocku3d","group":"User",
		"uploaded":1099511627776,"downloaded":549755813888,"buffer":549755813888,
		"ratio":2.0,"seedbonus":1234.5,"seeding":12,"hit_and_runs":0
	}`)

	want := map[string]any{
		"uploaded": "1.00 TiB", "downloaded": "512.00 GiB", "buffer": "512.00 GiB",
		"ratio": 2.0, "seeding": 12.0, "hit_and_runs": 0.0,
		"bonus_points": 1234.5, // api_field_map rename still applies afterwards
	}
	for k, w := range want {
		if got, ok := data[k]; !ok {
			t.Errorf("missing field %q", k)
		} else if got != w {
			t.Errorf("%s = %#v, want %#v", k, got, w)
		}
	}
}

// TestFetchUnit3DPreformattedForkPassesThrough: forks (ReelFliX, Upload.cx)
// pre-format the same fields as strings. Those must survive untouched —
// converting them again would be catastrophic, and the JSON type is the only
// thing distinguishing the two shapes.
func TestFetchUnit3DPreformattedForkPassesThrough(t *testing.T) {
	data := fetchUnit3DBody(t, `{
		"username":"forku3d","group":"User",
		"uploaded":"620.01 GiB","downloaded":"314.88 GiB","buffer":"305.13 GiB",
		"ratio":1.97
	}`)

	want := map[string]any{
		"uploaded": "620.01 GiB", "downloaded": "314.88 GiB", "buffer": "305.13 GiB",
	}
	for k, w := range want {
		if got := data[k]; got != w {
			t.Errorf("%s = %#v, want %#v (fork strings must pass through)", k, got, w)
		}
	}
}

// TestFetchUnit3DNegativeBufferMatchesOtherFetchers: a user who has downloaded
// more than they uploaded has a negative buffer. BytesToSize floors that at
// zero, which is exactly what fetchGazelle and the custom fetcher's
// buffer_from_bytes already do — UNIT3D must not display it differently.
func TestFetchUnit3DNegativeBufferMatchesOtherFetchers(t *testing.T) {
	data := fetchUnit3DBody(t, `{
		"username":"deficit","uploaded":1073741824,"downloaded":2147483648,
		"buffer":-1073741824,"ratio":0.5
	}`)

	if got := data["buffer"]; got != "0.00 B" {
		t.Errorf("negative buffer = %#v, want %q to match the other fetchers", got, "0.00 B")
	}
	if got := data["uploaded"]; got != "1.00 GiB" {
		t.Errorf("uploaded = %#v, want 1.00 GiB", got)
	}
}

// TestFetchCustomAcceptsEmptyErrorField: many APIs return an "error" key on
// EVERY response and leave it empty on success. Treating the key's presence
// as failure rejected those payloads outright — and reported a bare "API
// error", since an empty field has no message to quote. Each shape below is
// a success that must be parsed normally.
func TestFetchCustomAcceptsEmptyErrorField(t *testing.T) {
	for _, empty := range []string{`""`, `false`, `null`, `0`, `{}`, `[]`} {
		t.Run(empty, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"error":%s,"status":"success","response":{
					"Username":"Starbuck","Class":"Viper","JoinDate":"2025-01-02",
					"Uploaded":300,"Downloaded":100,"SeedCount":92
				}}`, empty)
			}))
			defer ts.Close()

			c := NewClient(nebulanceRegistry(t, ts.URL), "")
			data, ferr := c.Fetch(models.Tracker{
				URL: ts.URL, Type: "custom", APIKey: "sekrit", Username: "Starbuck",
			})
			if ferr != nil {
				t.Fatalf("Fetch: %v — an empty error field means success", ferr)
			}
			if data["username"] != "Starbuck" {
				t.Errorf("username = %#v, want Starbuck", data["username"])
			}
		})
	}
}

// TestFetchCustomRejectsTruthyErrorShapes: the flip side — a populated error
// must still fail, carrying its message where the API provides one.
func TestFetchCustomRejectsTruthyErrorShapes(t *testing.T) {
	for _, tc := range []struct{ body, wantMsg string }{
		{`{"error":"bad key"}`, "bad key"},
		{`{"error":{"message":"rate limited"}}`, "rate limited"},
		{`{"error":true}`, "API error"},
		{`{"error":{"code":42}}`, "API error"},
	} {
		t.Run(tc.body, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, tc.body)
			}))
			defer ts.Close()

			c := NewClient(nebulanceRegistry(t, ts.URL), "")
			_, ferr := c.Fetch(models.Tracker{
				URL: ts.URL, Type: "custom", APIKey: "sekrit", Username: "Starbuck",
			})
			if ferr == nil || ferr.Kind != "api_error" {
				t.Fatalf("error = %v, want api_error", ferr)
			}
			if ferr.Err == nil || ferr.Err.Error() != tc.wantMsg {
				t.Errorf("message = %v, want %q", ferr.Err, tc.wantMsg)
			}
		})
	}
}

// TestFetchUnit3DExpandedStatsSchema covers the expanded UNIT3D user stats
// (Zenith 2026-07, proposed upstream) arriving on /api/user rather than a
// supplementary endpoint. Sizes are integer BYTES and seed times integer
// SECONDS: the byte fields must be formatted, and the second fields must NOT be
// (the UI's duration formatter takes raw seconds).
func TestFetchUnit3DExpandedStatsSchema(t *testing.T) {
	data := fetchUnit3DBody(t, `{
		"username":"Zenith","group":"User",
		"uploaded":"50 GiB","downloaded":"1 GiB","ratio":"50","buffer":"124 GiB",
		"seeding":12,"leeching":0,"seedbonus":"100.00","hit_and_runs":0,
		"seed_size":536870912000,"total_seedtime":8640000,"avg_seed_time":720000,
		"fl_tokens":15,"invites":3,"warnings":1,"uploads_approved":42,
		"upload_snatches":930,"real_ratio":4.25,
		"unread_mail":true,"unread_notifications":false
	}`)

	want := map[string]any{
		"seed_size":       "500.00 GiB", // was reaching the UI as "536870912000"
		"total_seedtime":  8640000.0,    // seconds stay raw
		"avg_seed_time":   720000.0,
		"fl_tokens":       15.0,
		"upload_snatches": 930.0,
		"real_ratio":      4.25,
		"unread_mail":     true,
		// The pre-formatted core strings this tracker sends pass through.
		"uploaded": "50 GiB", "buffer": "124 GiB",
	}
	for k, w := range want {
		got, ok := data[k]
		if !ok {
			t.Errorf("missing field %q", k)
			continue
		}
		if got != w {
			t.Errorf("%s = %#v, want %#v", k, got, w)
		}
	}
}

// TestFetchUnit3DRealRatioNull: real_ratio is null when actual downloaded bytes
// are zero. It must be absent rather than surfacing as 0 — "your real ratio is
// 0" is the opposite of "there is nothing to divide by".
func TestFetchUnit3DRealRatioNull(t *testing.T) {
	data := fetchUnit3DBody(t, `{"username":"fresh","ratio":"50","real_ratio":null}`)
	if v, ok := data["real_ratio"]; ok && v != nil {
		t.Errorf("real_ratio = %#v, want absent/nil", v)
	}
}

// TestFetchUnit3DActiveEvents: the structured event list must both survive for
// the detail page AND drive the flat canonical fields every other surface (and
// every alert rule) already speaks.
// freezeNow pins the clock the event normaliser reads, so a fixture with a
// fixed end date stays "recent" no matter when the test runs.
func freezeNow(t *testing.T, at string) {
	t.Helper()
	fixed, err := time.Parse(time.RFC3339, at)
	if err != nil {
		t.Fatal(err)
	}
	prev := now
	now = func() time.Time { return fixed }
	t.Cleanup(func() { now = prev })
}

// Trackers do not always take an event down when it ends — Aither's events
// endpoint kept reporting freeleech "until the 5th" well into the month. A
// day or two of "Ended" is useful; ten days of it is not.
func TestStaleEventsAreDropped(t *testing.T) {
	freezeNow(t, "2026-09-15T12:00:00Z")
	data := fetchUnit3DBody(t, `{
		"username":"Zenith",
		"active_events":[
			{"type":"global_freeleech","name":"Long gone","status":"live","ends_at":"2026-09-05T16:00:00+00:00"},
			{"type":"double_upload","name":"Just ended","status":"live","ends_at":"2026-09-14T16:00:00+00:00"},
			{"type":"upload_contest","name":"Still on","status":"live","ends_at":"2026-09-20T00:00:00+00:00"}
		]
	}`)
	evs, _ := data["active_events"].([]any)
	if len(evs) != 2 {
		t.Fatalf("active_events = %#v, want the two within 48h", data["active_events"])
	}
	if got := data["active_event"]; got != "Double Upload — Just ended · Upload Contest — Still on" {
		t.Errorf("active_event = %#v", got)
	}
	// The whole list stale → no events at all, not an empty list.
	data = fetchUnit3DBody(t, `{"username":"Z","active_events":[
		{"type":"global_freeleech","status":"live","ends_at":"2026-09-01T00:00:00+00:00"}]}`)
	for _, f := range []string{"active_event", "active_events", "active_event_ends_at"} {
		if _, present := data[f]; present {
			t.Errorf("%s present for a tracker whose only event ended two weeks ago", f)
		}
	}
}

// A tracker's event times reach the page as attribute values, so anything that
// isn't a time must not survive as one (SR-01), and display fields must be text.
func TestEventFieldsAreValidated(t *testing.T) {
	freezeNow(t, "2026-09-15T12:00:00Z")
	data := fetchUnit3DBody(t, `{"username":"alice","active_events":[
		{"name":"Bad times","status":"live",
		 "ends_at":"\"><img src=x onerror=alert(1)>","starts_at":"soon"},
		{"name":{"nested":"object"},"title":"Fine","status":7,"ends_at":"2026-09-20T00:00:00+00:00"}
	]}`)
	evs, _ := data["active_events"].([]any)
	if len(evs) != 2 {
		t.Fatalf("active_events = %#v, want both events kept", data["active_events"])
	}
	bad := evs[0].(map[string]any)
	for _, f := range []string{"ends_at", "starts_at"} {
		if v, present := bad[f]; present {
			t.Errorf("%s = %#v survived; an unparsable time must be dropped", f, v)
		}
	}
	odd := evs[1].(map[string]any)
	if _, present := odd["name"]; present {
		t.Errorf("an object name survived: %#v", odd["name"])
	}
	if _, present := odd["status"]; present {
		t.Errorf("a numeric status survived: %#v", odd["status"])
	}
	if odd["label"] != "Fine" || odd["ends_at"] != int64(1789862400) {
		t.Errorf("valid fields lost: %#v", odd)
	}

	// A flood of events is capped rather than stored whole.
	var b strings.Builder
	b.WriteString(`{"username":"alice","active_events":[`)
	for i := 0; i < maxActiveEvents+10; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"name":"e","status":"upcoming"}`)
	}
	b.WriteString(`]}`)
	data = fetchUnit3DBody(t, b.String())
	if evs, _ := data["active_events"].([]any); len(evs) != maxActiveEvents {
		t.Errorf("kept %d events, want the cap %d", len(evs), maxActiveEvents)
	}
}

func TestFetchUnit3DActiveEvents(t *testing.T) {
	freezeNow(t, "2026-07-15T00:00:00Z")
	data := fetchUnit3DBody(t, `{
		"username":"Zenith",
		"active_events":[
			{"type":"global_freeleech","id":null,"name":"Global Freeleech","description":null,
			 "icon":null,"status":"live","url":null,"starts_at":null,
			 "ends_at":"2026-08-01T00:00:00+00:00"},
			{"type":"upload_contest","id":7,"name":"July Upload Contest",
			 "description":"Upload approved releases.","icon":"fas fa-upload","status":"live",
			 "url":"https://znth.cx/upload-contests/7",
			 "starts_at":"2026-07-01T00:00:00+00:00","ends_at":"2026-07-31T23:59:59+00:00",
			 "awarded":false,"user_progress":{"uploads":6,"rank":2}},
			{"type":"double_upload","name":"August Double Up","status":"upcoming",
			 "ends_at":"2026-09-01T00:00:00+00:00"}
		]
	}`)

	// Banner text: live events only, in order — the upcoming one is listed but
	// must not be announced as running.
	if got := data["active_event"]; got != "Global Freeleech · July Upload Contest" {
		t.Errorf("active_event = %#v", got)
	}
	// Countdown targets the SOONEST live end (the contest, not the freeleech).
	wantEnd, _ := time.Parse(time.RFC3339, "2026-07-31T23:59:59+00:00")
	if got := data["active_event_ends_at"]; got != wantEnd.Unix() {
		t.Errorf("active_event_ends_at = %#v, want %d", got, wantEnd.Unix())
	}

	evs, ok := data["active_events"].([]any)
	if !ok || len(evs) != 3 {
		t.Fatalf("active_events = %#v, want 3 entries", data["active_events"])
	}
	first, _ := evs[0].(map[string]any)
	if _, present := first["url"]; present {
		t.Error("null fields must be dropped, not stored as null")
	}
	wantFLEnd, _ := time.Parse(time.RFC3339, "2026-08-01T00:00:00+00:00")
	if first["ends_at"] != wantFLEnd.Unix() {
		t.Errorf("ends_at = %#v, want unix %d", first["ends_at"], wantFLEnd.Unix())
	}
	second, _ := evs[1].(map[string]any)
	if second["url"] != "https://znth.cx/upload-contests/7" {
		t.Errorf("url dropped: %#v", second)
	}
	if _, ok := second["user_progress"].(map[string]any); !ok {
		t.Errorf("user_progress must pass through untouched: %#v", second["user_progress"])
	}
}

// TestFetchUnit3DActiveEventsEmpty: no events is not the same as a tracker that
// reports events and currently has none pending — an empty array must not be
// stored as a field at all.
func TestFetchUnit3DActiveEventsEmpty(t *testing.T) {
	data := fetchUnit3DBody(t, `{"username":"quiet","active_events":[]}`)
	if _, ok := data["active_events"]; ok {
		t.Errorf("empty active_events stored: %#v", data["active_events"])
	}
	if _, ok := data["active_event"]; ok {
		t.Errorf("empty active_events produced a banner: %#v", data["active_event"])
	}
}

// TestEventNameFallsBackToType: name is nullable; the type slug is always there.
func TestEventNameFallsBackToType(t *testing.T) {
	got := eventName(map[string]any{"type": "upload_contest"})
	if got != "Upload Contest" {
		t.Errorf("eventName = %q, want %q", got, "Upload Contest")
	}
}

// antnebResponse is the ANT/NEB api.php user envelope. Values are invented —
// this shape carries a live IRC key, an email address and an inviter's handle
// in production, none of which belong in a repository.
const antnebResponse = `{
  "status": "success",
  "response": {
    "ID": 1001,
    "Username": "TestUser",
    "Inviter": { "InviterID": 1002, "Username": "OtherUser" },
    "Email": "test-user@example.invalid",
    "IRCKey": "0000000000000000000000000000feed",
    "LastAccess": "2026-07-27 03:02:47",
    "Uploaded": 3221225472,
    "Downloaded": 1073741824,
    "Orbs": 742190,
    "Uploads": 0,
    "Adoptions": 1,
    "SeedCount": 320,
    "SeedSize": 2199023255552,
    "UnreadMail": false,
    "Invites": 0,
    "Class": "User",
    "SubClasses": null,
    "JoinDate": "2026-03-05 01:18:59",
    "Grabbed": 367,
    "Snatched": 21,
    "ForumPosts": 2,
    "paranoia": ["None"]
  }
}`

// TestFetchGazelleANTNEBType drives the REAL defs/types/gazelle_antneb.json,
// so the shipped type definition itself is what's under test — Anthelion and
// Nebulance both inherit their endpoint and field map from it.
func TestFetchGazelleANTNEBType(t *testing.T) {
	var gotPath, gotKeyParam, gotLegacyParam, gotUser string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotKeyParam = r.URL.Query().Get("api_key")
		gotLegacyParam = r.URL.Query().Get("apikey")
		gotUser = r.URL.Query().Get("user")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, antnebResponse)
	}))
	defer ts.Close()

	reg, err := defs.Load("../../defs")
	if err != nil {
		t.Fatalf("defs.Load: %v", err)
	}
	c := NewClient(reg, "")
	data, ferr := c.Fetch(models.Tracker{
		URL: ts.URL, Type: "gazelle_antneb", APIKey: "sekrit", Username: "TestUser",
	})
	if ferr != nil {
		t.Fatalf("Fetch: %v", ferr)
	}

	if gotPath != "/api.php" {
		t.Errorf("path = %q, want /api.php", gotPath)
	}
	// The parameter ANT asked us to move to. The old spelling must be gone:
	// sending both would leave which one is honoured up to the server.
	if gotKeyParam != "sekrit" {
		t.Errorf("api_key query = %q, want the key", gotKeyParam)
	}
	if gotLegacyParam != "" {
		t.Errorf("legacy apikey query should not be sent, got %q", gotLegacyParam)
	}
	if gotUser != "TestUser" {
		t.Errorf("user query = %q, want the username", gotUser)
	}

	want := map[string]any{
		"user_id": 1001, "username": "TestUser", "group": "User",
		"join_date": "2026-03-05", // datetime trimmed to the date
		"uploaded":  "3.00 GiB", "downloaded": "1.00 GiB", "buffer": "2.00 GiB",
		"ratio": 3.0, "seed_size": "2.00 TiB",
		"bonus_points":     742190.0, // points keep their precision
		"uploads_approved": 0, "adoptions": 1, "seeding": 320,
		"grabbed": 367, "snatched": 21, "forum_posts": 2, "invites": 0,
		"unread_mail": "false",
	}
	for key, expected := range want {
		if got := data[key]; got != expected {
			t.Errorf("%s = %#v, want %#v", key, got, expected)
		}
	}

	// The response carries the user's IRC key, email address and the handle of
	// whoever invited them. Every mapped field is written to the stats database
	// and rendered on the profile panel, so mapping any of these would put a
	// live credential on screen and into a file users are asked to attach to
	// bug reports. This assertion is the guard on that.
	for _, leak := range []string{"IRCKey", "irc_key", "Email", "email", "Inviter", "inviter", "paranoia"} {
		if v, present := data[leak]; present {
			t.Errorf("sensitive field %q must not be mapped (got %#v)", leak, v)
		}
	}
	for _, v := range data {
		if s, ok := v.(string); ok && strings.Contains(s, "0000000000000000000000000000feed") {
			t.Error("the IRC key leaked into a mapped field")
		}
	}
}

// TestFetcherCapabilitiesMatchDefs pins the two hardcoded Gazelle fetchers to
// the capability lists their type defs advertise.
//
// Those lists are the only description of what these fetchers return — the defs
// carry no field map for them — so without this they would drift the first time
// someone adds a field to the Go code, and the UI would go on promising the old
// set. Every field the fetcher produces from a maximal response must be
// declared, and every declared field must be reachable.
func TestFetcherCapabilitiesMatchDefs(t *testing.T) {
	reg, err := defs.Load("../../defs")
	if err != nil {
		t.Fatalf("defs.Load: %v", err)
	}

	cases := []struct {
		typeKey string
		handler http.HandlerFunc
	}{
		{"gazelle_json", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Query().Get("action") {
			case "index":
				fmt.Fprint(w, `{"status":"success","response":{
					"username":"listener","id":42,"giftTokens":30,"meritTokens":109,
					"userstats":{"uploaded":300,"downloaded":100,"ratio":3,"requiredratio":0.6,"class":"Elite"}}}`)
			case "user":
				fmt.Fprint(w, `{"status":"success","response":{"username":"listener",
					"stats":{"joinedDate":"2025-02-03 04:05:06","uploaded":300,"downloaded":100,"ratio":3,"buffer":200,"requiredRatio":0.6},
					"personal":{"class":"Elite","warned":true,"enabled":true},
					"community":{"posts":1,"requestsFilled":2,"perfectFlacs":500,"uploaded":50,"groups":510,"seeding":20,"leeching":1,"snatched":30,"invited":4}}}`)
			case "community_stats":
				fmt.Fprint(w, `{"status":"success","response":{"leeching":1,"seeding":"20","snatched":"30","seedingsize":"476.55 GB"}}`)
			default:
				http.Error(w, "unexpected action", http.StatusBadRequest)
			}
		}},
		{"gazelle_games", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Query().Get("request") {
			case "quick_user":
				fmt.Fprint(w, `{"status":"success","response":{"username":"player","id":24,
					"userstats":{"uploaded":4398046511104,"downloaded":1099511627776,"ratio":4,"requiredratio":0.6,"class":"Legendary Gamer"}}}`)
			case "user_stats_ratio":
				fmt.Fprint(w, `{"status":"success","response":{"uploaded":4398046511104,"downloaded":1099511627776,
					"ratio":4,"buffer":3298534883328,"disposable":3848290697216,"reqratio":0.6}}`)
			case "user":
				// Every optional pointer populated — a capability is "can this
				// arrive at all", so the fixture has to offer all of them.
				fmt.Fprint(w, `{"status":"success","response":{"username":"player",
					"stats":{"joinedDate":"2025-01-02 03:04:05","ratio":"4.0","requiredRatio":0.6,"shareScore":1.25,"gold":1000},
					"personal":{"class":"Legendary Gamer","hnrs":3,"warned":true,"invites":2},
					"community":{"hourlyGold":2.5,"actualPosts":7,"ircActualLines":14,"seeding":20,"leeching":2,"snatched":100,"uniqueSnatched":90,"seedSize":34359738368},
					"achievements":{"userLevel":"Legendary Gamer","nextLevel":"Master Gamer","totalPoints":3000,"pointsToNextLvl":1200}}}`)
			default:
				http.Error(w, "unexpected request", http.StatusBadRequest)
			}
		}},
	}

	for _, tc := range cases {
		t.Run(tc.typeKey, func(t *testing.T) {
			ts := httptest.NewServer(tc.handler)
			defer ts.Close()

			// The URL matches no def, so capabilities resolve to the TYPE's
			// declared baseline — which is what's under test.
			declared := map[string]bool{}
			for _, f := range reg.ResolveCapabilities(ts.URL, tc.typeKey).APIStats {
				declared[f] = true
			}
			if len(declared) == 0 {
				t.Fatalf("type %q declares no api_stats", tc.typeKey)
			}

			data, ferr := NewClient(reg, "").Fetch(models.Tracker{
				URL: ts.URL, Type: tc.typeKey, APIKey: "sekrit", Username: "player",
			})
			if ferr != nil {
				t.Fatalf("Fetch: %v", ferr)
			}

			for field := range data {
				if !declared[field] {
					t.Errorf("fetcher returns %q but the type def does not declare it", field)
				}
				delete(declared, field)
			}
			for field := range declared {
				t.Errorf("type def declares %q but the fetcher never produces it", field)
			}
		})
	}
}

// TestFetchUnit3DDataEnvelope covers the response shape LST moved to in
// 2026-08: stats nested under "data", with a sibling "api_key" object carrying
// an expiry. Before the unwrap this parsed cleanly and produced NOTHING — every
// canonical field missed, with no error anywhere to notice.
func TestFetchUnit3DDataEnvelope(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/user" {
			t.Errorf("path = %q, want /api/user", r.URL.Path)
		}
		fmt.Fprint(w, `{
			"data": {
				"username":"testuser","group":"Whale",
				"uploaded":"4.57 TiB","downloaded":"312.64 GiB","ratio":"14.97",
				"buffer":"11.12 TiB","seeding":953,"leeching":0,
				"seedbonus":"5473638.36","hit_and_runs":0
			},
			"api_key": { "expires_at": "2026-11-25T00:00:00+00:00" }
		}`)
	}))
	defer ts.Close()

	reg, err := defs.Load("../../defs")
	if err != nil {
		t.Fatalf("defs.Load: %v", err)
	}
	c := NewClient(reg, "")
	data, ferr := c.Fetch(models.Tracker{URL: ts.URL, Type: "unit3d", APIKey: "sekrit"})
	if ferr != nil {
		t.Fatalf("Fetch: %v", ferr)
	}
	want := map[string]any{
		"username": "testuser", "group": "Whale",
		"uploaded": "4.57 TiB", "downloaded": "312.64 GiB", "ratio": "14.97",
		"buffer": "11.12 TiB", "seeding": 953.0, "leeching": 0.0,
		"bonus_points": "5473638.36", "hit_and_runs": 0.0,
		"api_key_expires_at": "2026-11-25T00:00:00+00:00",
	}
	for key, expected := range want {
		if got := data[key]; got != expected {
			t.Errorf("%s = %#v, want %#v", key, got, expected)
		}
	}
	// The envelope itself and the credential object must not survive into the
	// stat layer — the second is what stops a future token field being stored.
	for _, gone := range []string{"data", "api_key", "seedbonus"} {
		if _, ok := data[gone]; ok {
			t.Errorf("%q should not survive: %+v", gone, data)
		}
	}
}

// TestUnwrapUnit3DEnvelopeLeavesUnrelatedDataAlone guards the marker check: a
// flat response that merely happens to carry a "data" object must pass through
// untouched, or the unwrap would eat real fields.
func TestUnwrapUnit3DEnvelopeLeavesUnrelatedDataAlone(t *testing.T) {
	raw := map[string]any{
		"username": "testuser",
		"ratio":    "1.50",
		"data":     map[string]any{"unrelated": 1.0},
	}
	got := unwrapUnit3DEnvelope(raw)
	if got["username"] != "testuser" || got["ratio"] != "1.50" {
		t.Errorf("flat fields lost: %+v", got)
	}
	inner, ok := got["data"].(map[string]any)
	if !ok || inner["unrelated"] != 1.0 {
		t.Errorf("unrelated data object should be preserved: %+v", got)
	}
}

// TestUnwrapUnit3DEnvelopeInnerWinsCollision fixes the precedence: the envelope
// holds the stats, the outer level describes the request.
func TestUnwrapUnit3DEnvelopeInnerWinsCollision(t *testing.T) {
	got := unwrapUnit3DEnvelope(map[string]any{
		"ratio": "outer",
		"data":  map[string]any{"username": "testuser", "ratio": "inner"},
		"extra": "kept",
	})
	if got["ratio"] != "inner" {
		t.Errorf("ratio = %#v, want inner value to win", got["ratio"])
	}
	if got["extra"] != "kept" {
		t.Errorf("sibling of data should be kept: %+v", got)
	}
	if _, ok := got["data"]; ok {
		t.Errorf("envelope key should be consumed: %+v", got)
	}
}

// TestExtractAPIKeyExpiryDropsCredentialObject: the nested object goes even
// when there is no usable expiry in it.
func TestExtractAPIKeyExpiryDropsCredentialObject(t *testing.T) {
	data := map[string]any{"api_key": map[string]any{"expires_at": ""}}
	extractAPIKeyExpiry(data)
	if _, ok := data["api_key"]; ok {
		t.Errorf("api_key object should be removed: %+v", data)
	}
	if _, ok := data[APIKeyExpiryField]; ok {
		t.Errorf("blank expiry should not be recorded: %+v", data)
	}
}

// unit3dExtendedRegistry is unit3dRegistry plus an extended-stats endpoint on
// the tracker def, so the supplementary-fetch path can be exercised.
func unit3dExtendedRegistry(t *testing.T, baseURL string) *defs.Registry {
	t.Helper()
	dir := t.TempDir()
	for _, sub := range []string{"types", "trackers"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	typeJSON := `{"schema_version":1,"key":"unit3d","label":"Unit3D",
		"api":{"kind":"unit3d"},
		"api_field_map":{"seedbonus":"bonus_points"}}`
	trackerJSON := fmt.Sprintf(`{"schema_version":1,"key":"u3d","name":"Test U3D",
		"abbr":"U3D","url":%q,"type":"unit3d",
		"extended_stats":{"path":"/api/user/stats","byte_fields":["seed_size"]}}`, baseURL)
	if err := os.WriteFile(filepath.Join(dir, "types", "unit3d.json"), []byte(typeJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "trackers", "u3d.json"), []byte(trackerJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := defs.Load(dir)
	if err != nil {
		t.Fatalf("defs.Load: %v", err)
	}
	return reg
}

// TestFetchUnit3DEnvelopeOnExtendedEndpoint: a tracker that wraps /api/user
// wraps its extended endpoint too — it's a site-wide API convention. With
// core-only envelope markers the extended response stayed wrapped and
// mergeExtended copied the literal "data" map in as a field, losing every
// extended stat and persisting a nested object to the stat layer.
func TestFetchUnit3DEnvelopeOnExtendedEndpoint(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/user":
			fmt.Fprint(w, `{
				"data":{"username":"testuser","group":"Whale","ratio":"14.97","seeding":953},
				"api_key":{"expires_at":"2026-11-25T00:00:00+00:00"}
			}`)
		case "/api/user/stats":
			fmt.Fprint(w, `{
				"data":{"seed_size":3005578784855,"avg_seed_time":864000,"real_ratio":"12.10"}
			}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	c := NewClient(unit3dExtendedRegistry(t, ts.URL), "")
	data, ferr := c.Fetch(models.Tracker{URL: ts.URL, Type: "unit3d", APIKey: "sekrit"})
	if ferr != nil {
		t.Fatalf("Fetch: %v", ferr)
	}
	want := map[string]any{
		"username": "testuser", "group": "Whale", "ratio": "14.97", "seeding": 953.0,
		"seed_size": "2.73 TiB", "avg_seed_time": 864000.0, "real_ratio": "12.10",
		"api_key_expires_at": "2026-11-25T00:00:00+00:00",
	}
	for key, expected := range want {
		if got := data[key]; got != expected {
			t.Errorf("%s = %#v, want %#v", key, got, expected)
		}
	}
	if _, ok := data["data"]; ok {
		t.Errorf("extended envelope should be unwrapped, not merged as a field: %+v", data)
	}
}

// An event list arriving from the extended endpoint gets the same validation
// and cap as one from /api/user; it used to be merged in after the check (QV-03).
// active_events that isn't a list is dropped, whichever endpoint sent it.
func TestNonListActiveEventsAreDropped(t *testing.T) {
	freezeNow(t, "2026-09-15T12:00:00Z")
	for _, raw := range []string{`{"name":"Freeleech","status":"live"}`, `"Freeleech"`, `null`, `3`} {
		data := fetchUnit3DBody(t, `{"username":"alice","active_events":`+raw+`}`)
		if v, present := data["active_events"]; present {
			t.Errorf("active_events %s from /api/user was stored as %#v", raw, v)
		}
	}

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/user":
			fmt.Fprint(w, `{"username":"alice","group":"User"}`)
		case "/api/user/stats":
			fmt.Fprint(w, `{"active_events":{"name":"Freeleech","status":"live"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	c := NewClient(unit3dExtendedRegistry(t, ts.URL), "")
	data, ferr := c.Fetch(models.Tracker{URL: ts.URL, Type: "unit3d", APIKey: "sekrit"})
	if ferr != nil {
		t.Fatalf("Fetch: %v", ferr)
	}
	if v, present := data["active_events"]; present {
		t.Errorf("an object from the extended endpoint was stored as active_events: %#v", v)
	}
}

func TestEventsFromExtendedEndpointAreValidated(t *testing.T) {
	freezeNow(t, "2026-09-15T12:00:00Z")
	var events strings.Builder
	events.WriteString(`{"name":"Bad","status":"live","ends_at":"\"><b>x</b>"}`)
	for range maxActiveEvents + 5 {
		events.WriteString(`,{"name":"e","status":"upcoming"}`)
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/user":
			fmt.Fprint(w, `{"username":"alice","group":"User"}`)
		case "/api/user/stats":
			fmt.Fprint(w, `{"active_events":[`+events.String()+`]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	c := NewClient(unit3dExtendedRegistry(t, ts.URL), "")
	data, ferr := c.Fetch(models.Tracker{URL: ts.URL, Type: "unit3d", APIKey: "sekrit"})
	if ferr != nil {
		t.Fatalf("Fetch: %v", ferr)
	}
	evs, _ := data["active_events"].([]any)
	if len(evs) != maxActiveEvents {
		t.Fatalf("kept %d events from the extended endpoint, want the cap %d", len(evs), maxActiveEvents)
	}
	if _, present := evs[0].(map[string]any)["ends_at"]; present {
		t.Errorf("an unparsable ends_at from the extended endpoint survived: %#v", evs[0])
	}
	if data["active_event"] != "Bad" {
		t.Errorf("active_event = %#v, want the live event's name derived after the merge", data["active_event"])
	}
}

// TestFetchUnit3DExtendedAPIKeyNeverPersisted is the regression test for the
// leak: mergeExtended copies every key the core response lacks, so sanitising
// only the core response made an extended api_key MORE likely to be stored —
// deleting the core copy removes the overlap that would have blocked the merge.
func TestFetchUnit3DExtendedAPIKeyNeverPersisted(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/user":
			// Flat, and carrying no api_key of its own — the case where the
			// core response cannot shadow the extended one.
			fmt.Fprint(w, `{"username":"testuser","group":"User","ratio":"2.00","seeding":10}`)
		case "/api/user/stats":
			fmt.Fprint(w, `{
				"seed_size":1073741824,
				"api_key":{"expires_at":"2027-01-01T00:00:00+00:00","token":"SHOULD-NEVER-BE-STORED"}
			}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	c := NewClient(unit3dExtendedRegistry(t, ts.URL), "")
	data, ferr := c.Fetch(models.Tracker{URL: ts.URL, Type: "unit3d", APIKey: "sekrit"})
	if ferr != nil {
		t.Fatalf("Fetch: %v", ferr)
	}
	if _, ok := data["api_key"]; ok {
		t.Errorf("api_key object from the extended endpoint must not reach the stat layer: %+v", data)
	}
	for k, v := range data {
		if s, ok := v.(string); ok && strings.Contains(s, "SHOULD-NEVER-BE-STORED") {
			t.Errorf("credential material leaked via %q: %+v", k, data)
		}
	}
	// The expiry itself is still useful and should be kept.
	if got := data["api_key_expires_at"]; got != "2027-01-01T00:00:00+00:00" {
		t.Errorf("api_key_expires_at = %#v, want the extended endpoint's expiry", got)
	}
}

// hhdRegistry mirrors defs/trackers/homiehelpdesk.json's wiring onto a test
// server URL, so the real def's field map can be exercised end-to-end.
func hhdRegistry(t *testing.T, baseURL string) *defs.Registry {
	t.Helper()
	dir := t.TempDir()
	for _, sub := range []string{"types", "trackers"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	typeJSON := `{"schema_version":1,"key":"unit3d","label":"Unit3D",
		"api":{"kind":"unit3d"},
		"api_field_map":{"seedbonus":"bonus_points"}}`
	trackerJSON := fmt.Sprintf(`{"schema_version":1,"key":"hhd","name":"HHD",
		"abbr":"HHD","url":%q,"type":"unit3d",
		"api_field_map":{"joined_at":"join_date","seedtime_total":"total_seedtime","uploads_count":"uploads_approved"}}`, baseURL)
	if err := os.WriteFile(filepath.Join(dir, "types", "unit3d.json"), []byte(typeJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "trackers", "hhd.json"), []byte(trackerJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := defs.Load(dir)
	if err != nil {
		t.Fatalf("defs.Load: %v", err)
	}
	return reg
}

// TestFetchUnit3DHHDResponseShape covers HHD, the first UNIT3D tracker to
// report a join date from /api/user.
//
// The join_date assertion is the one that matters: pathways parses it with a
// strict time.Parse("2006-01-02"), so an untrimmed "2026-08-21T03:58:59+00:00"
// would make a year-old account read as brand new and quietly fail every age
// requirement in the ladder.
func TestFetchUnit3DHHDResponseShape(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/user" {
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer sekrit" {
			t.Errorf("Authorization = %q, want Bearer (HHD rejects ?api_token=)", got)
		}
		fmt.Fprint(w, `{
			"username":"testuser","group":"User",
			"uploaded":"51.61 GiB","downloaded":"1 GiB","ratio":51.61,"buffer":"128.03 GiB",
			"seedbonus":"11340.00","seeding":455,"leeching":0,"hit_and_runs":0,
			"seed_size":"5.06 TiB","avg_seed_time":"1D  4h  30m  20s",
			"fl_tokens":0,"invites":0,
			"real_uploaded":1730497944,"real_downloaded":0,
			"joined_at":"2026-08-21T03:58:59+00:00","last_login":"2026-08-30T01:12:50+00:00",
			"seedtime_total":46692286,"uploads_count":0,"downloads_count":0
		}`)
	}))
	defer ts.Close()

	c := NewClient(hhdRegistry(t, ts.URL), "")
	data, ferr := c.Fetch(models.Tracker{URL: ts.URL, Type: "unit3d", APIKey: "sekrit"})
	if ferr != nil {
		t.Fatalf("Fetch: %v", ferr)
	}
	want := map[string]any{
		"username": "testuser", "group": "User",
		"uploaded": "51.61 GiB", "downloaded": "1 GiB", "ratio": 51.61,
		"buffer": "128.03 GiB", "bonus_points": "11340.00",
		"seeding": 455.0, "leeching": 0.0, "hit_and_runs": 0.0,
		"seed_size": "5.06 TiB", "avg_seed_time": "1D  4h  30m  20s",
		"fl_tokens": 0.0, "invites": 0.0,
		"join_date":        "2026-08-21", // trimmed from the ISO datetime
		"total_seedtime":   46692286.0,
		"uploads_approved": 0.0,
		// NOT trimmed, unlike join_date above: nothing parses it yet, and a
		// future login-recency rule may want the time of day.
		"last_login": "2026-08-30T01:12:50+00:00",
	}
	for key, expected := range want {
		if got := data[key]; got != expected {
			t.Errorf("%s = %#v, want %#v", key, got, expected)
		}
	}
	// real_uploaded arrives as a byte NUMBER and must be converted, unlike the
	// pre-formatted core values beside it.
	if got, ok := data["real_uploaded"].(string); !ok || !strings.HasSuffix(got, "GiB") {
		t.Errorf("real_uploaded = %#v, want a converted size string", data["real_uploaded"])
	}
	if _, ok := data["seedbonus"]; ok {
		t.Errorf("seedbonus alias should be normalized away: %+v", data)
	}
}

// TestFetchedSizesHavePlainSpaces: a size formatted with a non-breaking space
// must still read as a size, or its targets and totals see nothing.
func TestFetchedSizesHavePlainSpaces(t *testing.T) {
	data := fetchUnit3DBody(t, `{"username":"alice","seed_size":"8.27\u00a0TiB","real_uploaded":"1.50\u202fGiB"}`)
	for field, want := range map[string]float64{"seed_size": 8.27 * 1024, "real_uploaded": 1.5} {
		s, _ := data[field].(string)
		if got := parse.SizeToGiB(s); got == nil || *got != want {
			t.Errorf("%s = %q, reads as %v, want %v GiB", field, s, got, want)
		}
	}
}

// TestSeedTimeParsesHHDFormat confirms the formatted avg_seed_time HHD returns
// resolves to exactly the avg_seed_time_raw it reports alongside it — which is
// why the _raw twin is deliberately left unmapped in the def.
func TestSeedTimeParsesHHDFormat(t *testing.T) {
	got := parse.SeedTimeToSeconds("1D  4h  30m  20s")
	if got == nil || *got != 102620 {
		t.Errorf("SeedTimeToSeconds = %v, want 102620 (avg_seed_time_raw)", got)
	}
}

// ── UNIT3D: bool fields, events endpoint, named zones ────────────────────────

// unit3dForkRegistry writes a UNIT3D tracker declaring the three fork
// mechanisms Aither needed: renamed stat fields, unread COUNTS that must
// become flags, and a site-events endpoint.
func unit3dForkRegistry(t *testing.T, baseURL string) *defs.Registry {
	t.Helper()
	return unit3dForkRegistryWith(t, baseURL, `{"path":"/api/events/global-free-leech",
		"active_field":"is_global_free_leech","until_field":"global_free_leech_until"}`)
}

// unit3dForkRegistryWith is unit3dForkRegistry with the given events block.
func unit3dForkRegistryWith(t *testing.T, baseURL, events string) *defs.Registry {
	t.Helper()
	dir := t.TempDir()
	for _, sub := range []string{"types", "trackers"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	typeJSON := `{"schema_version":1,"key":"unit3d","label":"UNIT3D",
		"api":{"kind":"unit3d"},
		"api_field_map":{"seedbonus":"bonus_points"}}`
	trackerJSON := fmt.Sprintf(`{
		"schema_version":1,"key":"fork","name":"Fork","abbr":"FK",
		"url":%q,"type":"unit3d",
		"api_field_map":{"seeding_size":"seed_size","avg_seedtime":"avg_seed_time",
			"torrent_uploads_month":"monthly_uploads","total_uploads":"uploads_approved"},
		"api_drop_fields":["uploaded_bytes"],
		"api":{"bool_fields":{"unread_pms":"unread_mail","unread_notifications":"unread_notifications"}},
		"events":%s
	}`, baseURL, events)
	if err := os.WriteFile(filepath.Join(dir, "types", "unit3d.json"), []byte(typeJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "trackers", "fork.json"), []byte(trackerJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := defs.Load(dir)
	if err != nil {
		t.Fatalf("defs.Load: %v", err)
	}
	return reg
}

// TestFetchUnit3DForkMappings covers the whole Aither shape in one pass.
//
// The byte conversion is the subtle one: it is keyed on CANONICAL names, so a
// fork calling seed size something of its own only gets converted if the
// rename happens FIRST. It didn't, and seeding_size reached the UI as a raw
// byte count.
func TestFetchUnit3DForkMappings(t *testing.T) {
	freezeNow(t, "2026-09-04T00:00:00Z")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/user":
			fmt.Fprint(w, `{
				"username":"U","group":"Zeus","ratio":"2.58",
				"uploaded":1349769579652,"downloaded":523582134782,"buffer":2850841814348,
				"seeding_size":17001700882929,"avg_seedtime":5626042,
				"total_uploads":0,"torrent_uploads_month":0,
				"unread_pms":0,"unread_notifications":1,"seedbonus":"333304.60",
				"uploaded_bytes":1349769579652,"next_groups":[{"name":"Titan"}],"links":{"self":"/u"}}`)
		case "/api/events/global-free-leech":
			fmt.Fprint(w, `{"is_global_free_leech":true,"global_free_leech_until":"09/05/2026 1:00 AM EST"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	c := NewClient(unit3dForkRegistry(t, ts.URL), "")
	data, ferr := c.Fetch(models.Tracker{URL: ts.URL, Type: "unit3d", APIKey: "k"})
	if ferr != nil {
		t.Fatalf("Fetch: %v", ferr)
	}

	want := map[string]any{
		"seed_size":            "15.46 TiB", // renamed THEN byte-converted
		"avg_seed_time":        float64(5626042),
		"uploads_approved":     float64(0),
		"monthly_uploads":      float64(0),
		"unread_mail":          "false", // count 0 → flag
		"unread_notifications": "true",  // count 1 → flag
		"bonus_points":         "333304.60",
		"active_event":         "Global freeleech mode activated",
	}
	for k, w := range want {
		if got, ok := data[k]; !ok {
			t.Errorf("missing field %q", k)
		} else if got != w {
			t.Errorf("%s = %#v, want %#v", k, got, w)
		}
	}
	// The converted count must not linger as a stray stat of its own.
	if _, ok := data["unread_pms"]; ok {
		t.Errorf("unread_pms survived conversion: %#v", data["unread_pms"])
	}
	// api_drop_fields discards a redundant twin; lists and objects never reach
	// the stat layer, where they would be listed as "[object Object]".
	for _, k := range []string{"uploaded_bytes", "next_groups", "links"} {
		if _, ok := data[k]; ok {
			t.Errorf("%s should have been dropped: %#v", k, data[k])
		}
	}
	// 1:00 AM EST is 06:00 UTC. Parsing it as a bare timestamp — which is what
	// time.Parse does with an abbreviation it can't resolve — lands on 01:00
	// and puts every countdown five hours out.
	wantEnd := time.Date(2026, 9, 5, 6, 0, 0, 0, time.UTC).Unix()
	if got := data["active_event_ends_at"]; got != wantEnd {
		t.Errorf("active_event_ends_at = %v, want %v (%s)", got, wantEnd,
			time.Unix(wantEnd, 0).UTC().Format(time.RFC3339))
	}
}

// TestFetchUnit3DEventInactive: no event running means no event fields at all,
// rather than a banner saying a promotion is on when it isn't.
func TestFetchUnit3DEventInactive(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/events/global-free-leech" {
			fmt.Fprint(w, `{"is_global_free_leech":false,"global_free_leech_until":"12/23/2017 3:00 PM EST"}`)
			return
		}
		fmt.Fprint(w, `{"username":"U","ratio":"1.0"}`)
	}))
	defer ts.Close()

	c := NewClient(unit3dForkRegistry(t, ts.URL), "")
	data, ferr := c.Fetch(models.Tracker{URL: ts.URL, Type: "unit3d", APIKey: "k"})
	if ferr != nil {
		t.Fatalf("Fetch: %v", ferr)
	}
	for _, f := range []string{"active_event", "active_events", "active_event_ends_at"} {
		if v, ok := data[f]; ok {
			t.Errorf("%s = %#v, want nothing while no event is running", f, v)
		}
	}
}

// TestFetchUnit3DEventList: an endpoint may answer with the list of running
// events instead of one flag. It reads like a list inside /api/user, and an
// empty one means no event fields at all.
func TestFetchUnit3DEventList(t *testing.T) {
	freezeNow(t, "2026-12-18T00:00:00Z")
	events := `{"active_events":[
		{"name":"Global Freeleech","ends_at":"2026-12-25T00:00:00Z"},
		{"name":"Double Upload","ends_at":"2026-12-20T00:00:00Z"}]}`
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/events" {
			fmt.Fprint(w, events)
			return
		}
		fmt.Fprint(w, `{"username":"alice","ratio":"1.0"}`)
	}))
	defer ts.Close()

	reg := unit3dForkRegistryWith(t, ts.URL, `{"path":"/api/events","list_field":"active_events"}`)
	fetch := func() map[string]any {
		t.Helper()
		data, ferr := NewClient(reg, "").Fetch(models.Tracker{URL: ts.URL, Type: "unit3d", APIKey: "k"})
		if ferr != nil {
			t.Fatalf("Fetch: %v", ferr)
		}
		return data
	}
	data := fetch()
	if got := data["active_event"]; got != "Global Freeleech · Double Upload" {
		t.Errorf("active_event = %#v, want both events named", got)
	}
	if want := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC).Unix(); data["active_event_ends_at"] != want {
		t.Errorf("active_event_ends_at = %v, want the soonest end, %v", data["active_event_ends_at"], want)
	}
	if evs, _ := data["active_events"].([]any); len(evs) != 2 {
		t.Errorf("active_events = %#v, want both kept for Detail", data["active_events"])
	}

	events = `{"active_events":[]}`
	data = fetch()
	for _, f := range []string{"active_event", "active_events", "active_event_ends_at"} {
		if v, ok := data[f]; ok {
			t.Errorf("%s = %#v, want nothing while no event is running", f, v)
		}
	}
}

// TestEventUnixNamedZones: time.Parse resolves an unknown zone abbreviation to
// a ZERO offset rather than failing, so every one of these would otherwise be
// silently wrong by its own offset.
func TestEventUnixNamedZones(t *testing.T) {
	cases := []struct {
		in   string
		want time.Time
	}{
		{"09/05/2026 1:00 AM EST", time.Date(2026, 9, 5, 6, 0, 0, 0, time.UTC)},
		{"09/05/2026 1:00 AM EDT", time.Date(2026, 9, 5, 5, 0, 0, 0, time.UTC)},
		{"09/05/2026 1:00 PM PST", time.Date(2026, 9, 5, 21, 0, 0, 0, time.UTC)},
		{"09/05/2026 1:00 AM UTC", time.Date(2026, 9, 5, 1, 0, 0, 0, time.UTC)},
		{"09/05/2026 11:00 AM AEST", time.Date(2026, 9, 5, 1, 0, 0, 0, time.UTC)},
		// Still handled: the ISO forms every other caller uses.
		{"2026-09-05T06:00:00Z", time.Date(2026, 9, 5, 6, 0, 0, 0, time.UTC)},
	}
	for _, tc := range cases {
		if got := eventUnix(tc.in); got != tc.want.Unix() {
			t.Errorf("eventUnix(%q) = %d (%s), want %d (%s)", tc.in,
				got, time.Unix(got, 0).UTC().Format(time.RFC3339),
				tc.want.Unix(), tc.want.Format(time.RFC3339))
		}
	}
	// An abbreviation we can't place safely (CST is US Central AND China
	// Standard) is left as parsed rather than guessed at.
	if eventUnix("09/05/2026 1:00 AM CST") == 0 {
		t.Error("an unplaceable zone should still yield a time, just an unadjusted one")
	}
}

// ── Custom: structured event list (event_list) ───────────────────────────────

// TestFetchCustomEventList: a custom def can surface site events.
//
// The field map carries scalars only, so an API reporting events as an ARRAY
// had them silently dropped — a custom-API tracker could not show a freeleech
// banner at all, however plainly its API said one was running. The list now
// goes through the same normaliser the UNIT3D path uses, so these render
// identically to every other tracker's events.
func TestFetchCustomEventList(t *testing.T) {
	freezeNow(t, "2026-09-03T00:00:00Z")
	dir := t.TempDir()
	for _, sub := range []string{"types", "trackers"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"username":"U","stats":{"ratio":1.35},
			"events":{"global":[
				{"type":"global_freeleech","ends_at":null},
				{"type":"movie_club","title":"The movie running","ends_at":"2026-09-04T12:00:00.000000Z"}]}}`)
	}))
	defer ts.Close()

	typeJSON := `{"schema_version":1,"key":"custom","label":"Custom API","api":{"kind":"custom"}}`
	trackerJSON := fmt.Sprintf(`{"schema_version":1,"key":"t","name":"T","abbr":"T","url":%q,"type":"custom",
		"api":{"path":"/api/user","auth_method":"api_key_header",
			"field_map":{"username":"username","stats.ratio":"ratio"},
			"event_list":"events.global"}}`, ts.URL)
	if err := os.WriteFile(filepath.Join(dir, "types", "custom.json"), []byte(typeJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "trackers", "t.json"), []byte(trackerJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := defs.Load(dir)
	if err != nil {
		t.Fatalf("defs.Load: %v", err)
	}

	data, ferr := NewClient(reg, "").Fetch(models.Tracker{URL: ts.URL, Type: "custom", APIKey: "k"})
	if ferr != nil {
		t.Fatalf("Fetch: %v", ferr)
	}
	// TWO events running at once, which is the case worth pinning: they are
	// both shown, joined with " · ", rather than one winning a priority
	// contest. A tier where global freeleech suppressed everything else would
	// hide the very thing a themed event exists to announce.
	//
	// A slug with no name of its own is prettified ("Global Freeleech"); one
	// with a title gets the title, prefixed by its type where that adds
	// meaning — "The movie running" alone says nothing about being a club pick.
	if got := data["active_event"]; got != "Global Freeleech · Movie Club — The movie running" {
		t.Errorf("active_event = %#v", got)
	}
	// The countdown follows the soonest REAL end — the null one contributes
	// nothing rather than reading as "ends at the epoch".
	wantEnd := time.Date(2026, 9, 4, 12, 0, 0, 0, time.UTC).Unix()
	if got := data["active_event_ends_at"]; got != wantEnd {
		t.Errorf("active_event_ends_at = %v, want %v", got, wantEnd)
	}
	list, ok := data["active_events"].([]any)
	if !ok || len(list) != 2 {
		t.Fatalf("active_events = %#v, want both events", data["active_events"])
	}
	// Each structured entry carries its display label, so the Detail page —
	// which renders this list rather than the flat banner string — shows the
	// same wording without re-deriving it. Reading name-or-type directly is
	// what made a movie-club pick render as the raw slug "movie_club".
	wantLabels := []string{"Global Freeleech", "Movie Club — The movie running"}
	for i, want := range wantLabels {
		if got := list[i].(map[string]any)["label"]; got != want {
			t.Errorf("active_events[%d].label = %#v, want %q", i, got, want)
		}
	}
	if _, hasNull := list[0].(map[string]any)["ends_at"]; hasNull {
		t.Error("a null ends_at should be dropped, not carried as a value")
	}
}

// TestFetchCustomNoEventList: a def that declares none, or an API reporting an
// empty list, must leave the event fields unset — an absent banner rather than
// an empty one.
func TestFetchCustomNoEventList(t *testing.T) {
	dir := t.TempDir()
	for _, sub := range []string{"types", "trackers"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"username":"U","events":{"global":[]}}`)
	}))
	defer ts.Close()

	typeJSON := `{"schema_version":1,"key":"custom","label":"Custom API","api":{"kind":"custom"}}`
	trackerJSON := fmt.Sprintf(`{"schema_version":1,"key":"t","name":"T","abbr":"T","url":%q,"type":"custom",
		"api":{"path":"/api/user","auth_method":"api_key_header",
			"field_map":{"username":"username"},"event_list":"events.global"}}`, ts.URL)
	_ = os.WriteFile(filepath.Join(dir, "types", "custom.json"), []byte(typeJSON), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "trackers", "t.json"), []byte(trackerJSON), 0o644)
	reg, err := defs.Load(dir)
	if err != nil {
		t.Fatalf("defs.Load: %v", err)
	}

	data, ferr := NewClient(reg, "").Fetch(models.Tracker{URL: ts.URL, Type: "custom", APIKey: "k"})
	if ferr != nil {
		t.Fatalf("Fetch: %v", ferr)
	}
	for _, f := range []string{"active_event", "active_events", "active_event_ends_at"} {
		if v, ok := data[f]; ok {
			t.Errorf("%s = %#v, want nothing", f, v)
		}
	}
}

// TestFetchTraxaryResponseShape pins the Traxary platform mapping against the
// shape PeerGarden's /api/user actually returned on the day it went live.
//
// Two things here are easy to break and silent when broken. Every stat is
// NESTED (stats.*, events.*, *group.title), so a single wrong path yields a
// tracker reporting nothing with no error anywhere. And the platform sends
// RFC3339 with six fractional digits — "2026-09-03T06:29:05.000000Z" — which
// drives both the login countdown and the event countdown.
func TestFetchTraxaryResponseShape(t *testing.T) {
	freezeNow(t, "2026-09-03T00:00:00Z")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/user" {
			t.Errorf("path = %q, want /api/user", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer sekrit" {
			t.Errorf("Authorization = %q, want Bearer API key", got)
		}
		// Null uploadgroup/internalgroup/premium are the normal case: an
		// account holds the concurrent memberships it has earned, and a new
		// one has none. They must simply be absent, never an empty string.
		fmt.Fprint(w, `{
			"username":"testuser",
			"autogroup":{"id":8,"title":"Seed","color":"#a8e6a3","icon":"fa-solid fa-seedling"},
			"uploadgroup":null,
			"internalgroup":null,
			"premium":{"type":null,"expires_at":null},
			"stats":{
				"uploaded":1073741824,"downloaded":536870912,"ratio":2,
				"buffer":536870912,"seeding":33,"leeching":1,"seedbonus":0,
				"hit_and_runs":0,"warnings":{"hnr":2,"manual":1},
				"seeding_size":2147483648,"avg_seedtime":12370.5152,
				"total_seedtime":6804,"total_uploads":0
			},
			"events":{"dm":3,"notifications":0,"tickets":1,
				"global":[{"type":"movie_club","title":"Dark City","ends_at":"2026-09-04T10:00:00.000000Z"}]},
			"last_seen":"2026-09-03T06:29:05.000000Z"
		}`)
	}))
	defer ts.Close()

	reg, err := defs.Load("../../defs")
	if err != nil {
		t.Fatalf("defs.Load: %v", err)
	}
	c := NewClient(reg, "")
	// No tracker def matches a localhost URL, so this exercises the TYPE's
	// mapping alone — which is the part every site on the platform shares.
	data, ferr := c.Fetch(models.Tracker{URL: ts.URL, Type: "traxary", APIKey: "sekrit"})
	if ferr != nil {
		t.Fatalf("Fetch: %v", ferr)
	}

	want := map[string]any{
		"username":   "testuser",
		"group":      "Seed",
		"uploaded":   "1.00 GiB",
		"downloaded": "512.00 MiB",
		"buffer":     "512.00 MiB",
		"seed_size":  "2.00 GiB",
		"ratio":      2.0,
		// Whole numbers arrive as int from the custom fetcher (ratio stays a
		// float, being genuinely fractional) — everything downstream reads
		// these as strings, so what matters is the value, not the width.
		"seeding":  33,
		"leeching": 1,
		// Two warning kinds summed into the one canonical count.
		"warnings": 3,
		// Counts → flags: a nonzero inbox is "true", an empty bell is "false".
		"unread_mail":          "true",
		"unread_notifications": "false",
		"open_tickets":         1,
		"last_login":           "2026-09-03T06:29:05.000000Z",
	}
	for key, expected := range want {
		if got := data[key]; got != expected {
			t.Errorf("%s = %#v (%T), want %#v (%T)", key, got, got, expected, expected)
		}
	}

	// Absent, not empty: a member of no upload/internal group has no such
	// field at all, so nothing downstream can read a blank as a real value.
	for _, key := range []string{"upload_group", "internal_group", "premium"} {
		if v, ok := data[key]; ok {
			t.Errorf("%s present as %#v for an account holding none", key, v)
		}
	}

	// The global events list becomes the banner fields, and the fractional
	// seconds must survive into a real countdown rather than a zero.
	// Prefixed with its type, because "Dark City" alone is a film title with a
	// countdown and no hint of what it is (see eventName).
	if got := data["active_event"]; got != "Movie Club — Dark City" {
		t.Errorf("active_event = %#v, want the type-prefixed title", got)
	}
	wantEnds := time.Date(2026, 9, 4, 10, 0, 0, 0, time.UTC).Unix()
	if got := data["active_event_ends_at"]; got != wantEnds {
		t.Errorf("active_event_ends_at = %#v, want %d", got, wantEnds)
	}
}

// TestEventNamePrefixesTypeWhenItAddsMeaning: an event's type is prefixed to
// its own name only when the name doesn't already say the same thing.
//
// Both halves matter. PeerGarden's movie club sends
// {"type":"movie_club","title":"Dark City"} — a film title that, alone, reads
// as a countdown to nothing identifiable. But a UNIT3D freeleech sends a type
// and a title that are the SAME words spelled differently, where prefixing
// would produce "Global Free Leech — Global Freeleech Weekend!".
func TestEventNamePrefixesTypeWhenItAddsMeaning(t *testing.T) {
	cases := []struct {
		name string
		ev   map[string]any
		want string
	}{
		{"type adds meaning", map[string]any{"type": "movie_club", "title": "Dark City"},
			"Movie Club — Dark City"},
		{"name spelling too", map[string]any{"type": "movie_club", "name": "Dark City"},
			"Movie Club — Dark City"},
		// Same words, different separators and a trailing "!" — still redundant.
		{"type restated in title", map[string]any{"type": "global-free-leech", "title": "Global Freeleech Weekend!"},
			"Global Freeleech Weekend!"},
		{"type restated exactly", map[string]any{"type": "double_upload", "name": "Double Upload"},
			"Double Upload"},
		// Nothing specific to say: the type IS the name.
		{"type only", map[string]any{"type": "global-free-leech"}, "Global Free Leech"},
		// No type to prefix with.
		{"name only", map[string]any{"name": "Anniversary"}, "Anniversary"},
		{"nothing usable", map[string]any{"status": "live"}, ""},
		// A short type that merely OPENS a longer word is not restated by it:
		// a contest whose winner is "Contestant of the Month" is a different
		// thing from the word it happens to begin, so the prefix stays.
		{"type opens a longer word", map[string]any{"type": "contest", "title": "Contestant of the Month"},
			"Contest — Contestant of the Month"},
		// …but a type that IS a whole word inside the name is restated, even
		// mid-compound: "Freeleech" says "leech".
		{"type ends a compound word", map[string]any{"type": "leech", "title": "Global Freeleech Weekend"},
			"Global Freeleech Weekend"},
		// Multi-word type spanning a word boundary in the name.
		{"type spans words", map[string]any{"type": "free_leech", "title": "Free Leech Friday"},
			"Free Leech Friday"},
		// "name" still wins over "title" when both are present.
		{"name beats title", map[string]any{"type": "movie_club", "name": "Feature", "title": "Other"},
			"Movie Club — Feature"},
	}
	for _, tc := range cases {
		if got := eventName(tc.ev); got != tc.want {
			t.Errorf("%s: eventName = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestRawHeaderProfile: api_key_header_raw sends the key as the whole
// Authorization value, method chooses the verb apart from it, and
// error_message_field reports the tracker's own reason for a refusal.
func TestRawHeaderProfile(t *testing.T) {
	for _, method := range []string{"", http.MethodPost} {
		want := method
		if want == "" {
			want = http.MethodGet
		}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != want || r.URL.RequestURI() != "/profile" {
				t.Errorf("got %s %s, want %s /profile", r.Method, r.URL.RequestURI(), want)
			}
			switch r.Header.Get("Authorization") {
			case "sample":
				fmt.Fprint(w, `{"success":true,"data":{"name":"demo","up":42,"down":21}}`)
			case "k-expired":
				fmt.Fprint(w, `{"success":false,"errorMessage":"key expired","data":{"name":"ignored"}}`)
			case "quiet":
				fmt.Fprint(w, `{"success":false}`)
			case "flagged":
				fmt.Fprint(w, `{"error":true,"success":false,"errorMessage":"key expired"}`)
			case "sk-echo-123":
				fmt.Fprint(w, `{"success":false,"errorMessage":"invalid key sk-echo-123"}`)
			case "sk-echo-456":
				fmt.Fprint(w, `{"error":"invalid key sk-echo-456"}`)
			default:
				t.Errorf("unexpected authorization header %q", r.Header.Get("Authorization"))
			}
		}))
		verb := ""
		if method != "" {
			verb = fmt.Sprintf(`"method":%q,`, method)
		}
		dir := t.TempDir()
		for name, body := range map[string]string{
			"types/custom.json": `{"schema_version":1,"key":"custom","label":"Custom API","api":{"kind":"custom","required_fields":["username"]}}`,
			"trackers/demo.json": fmt.Sprintf(`{"schema_version":1,"name":"Demo","key":"demo","abbr":"DM","url":%q,"type":"custom",
 "api":{"path":"/profile","auth_method":"api_key_header_raw",%s"success_field":"success","success_value":"true","error_message_field":"errorMessage",
 "field_map":{"data.name":"username"},"byte_fields":{"data.up":"uploaded","data.down":"downloaded"},"ratio_from_bytes":true}}`, server.URL, verb),
		} {
			path := filepath.Join(dir, name)
			if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(body), 0644); err != nil {
				t.Fatal(err)
			}
		}
		reg, err := defs.Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		c := NewClient(reg, "")
		tracker := models.Tracker{URL: server.URL, Type: "custom", APIKey: " sample "}
		data, failure := c.Fetch(tracker)
		if failure != nil || data["username"] != "demo" || fmt.Sprint(data["ratio"]) != "2" {
			t.Fatalf("%s profile: %v %v", want, data, failure)
		}
		// The tracker's own message wins over a bare "error": true, and a
		// message quoting the key back never carries it into the error.
		for key, reason := range map[string]string{
			"": "no_key", "k-expired": "key expired", "quiet": "unexpected success value", "flagged": "key expired",
			"sk-echo-123": "invalid key [redacted]", "sk-echo-456": "invalid key [redacted]",
		} {
			tracker.APIKey = key
			_, failure = c.Fetch(tracker)
			if failure == nil || !strings.Contains(failure.Error(), reason) || (strings.HasPrefix(key, "sk-") && strings.Contains(failure.Error(), key)) {
				t.Errorf("%s with key %q: got %v, want %q", want, key, failure, reason)
			}
		}
		server.Close()
	}
}
