package api

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/defs"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/store"
)

// harborDef is a tracker with rules and perks of every sort: a rank with part
// freeleech, one with all of it, and one whose perks are only labels or wrong.
const harborDef = `{"schema_version":1,"key":"quietharbor","name":"Quiet Harbor","abbr":"QH","type":"unit3d",
	"url":"https://quietharbor.invalid","aliases":["https://www.harbor-mirror.invalid"],"moved_from":["https://oldharbor.invalid"],
	"rules":{"min_ratio":0.4,"min_seed_days":3,"min_seed_hours_per_gib":5,"min_seed_hours_over_gib":10,"max_seed_days":21,
		"seed_exempt_ratio":1,"max_login_gap_days":60,"note":"Private to Yata"},
	"groups":[
		{"name":"Deckhand","style":{},"requirements":{},"perks":[
			{"icon":"","label":"Freeleech, says the label"},{"icon":"","label":"Wrong","kind":"freeleech","value":900}]},
		{"name":"Bosun","style":{"color":"var(--accent)","icon":"overlay"},"requirements":{"min_ratio":0.8},"perks":[{"icon":"","label":"Half","kind":"freeleech","value":50}]},
		{"name":"Captain","style":{"color":"#e5c07b","icon":"fas fa-ship text-info","sparkle":true},"requirements":{"min_ratio":1.5},"perks":[
			{"icon":"","label":"FL","kind":"freeleech","value":100},{"icon":"","label":"UL","kind":"upload_multiplier","value":2},
			{"icon":"","label":"HR","kind":"hnr_immune"},{"icon":"","label":"Send invites"}]}]}`

const driftDef = `{"schema_version":1,"key":"driftwood","name":"Driftwood","type":"unit3d","url":"https://driftwood.invalid",
	"rules":{"ratioless":true}}`

// standingDeps serves the made-up trackers above, and any more given.
func standingDeps(t *testing.T, more ...string) *Deps {
	t.Helper()
	d := testDeps(t)
	dir := t.TempDir()
	unit3d, err := os.ReadFile("../../defs/types/unit3d.json")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"types/unit3d.json": string(unit3d), "trackers/quietharbor.json": harborDef, "trackers/driftwood.json": driftDef,
	}
	for _, body := range more {
		var def struct{ Key string }
		if err := json.Unmarshal([]byte(body), &def); err != nil {
			t.Fatal(err)
		}
		files["trackers/"+def.Key+".json"] = body
	}
	for name, body := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if d.Reg, err = defs.Load(dir); err != nil {
		t.Fatal(err)
	}
	return d
}

func addStanding(t *testing.T, d *Deps, id, url string, enabled bool, fields map[string]any) {
	t.Helper()
	if err := d.Cfg.AddTracker(models.Tracker{ID: id, Name: "My " + id, URL: url, Type: "unit3d", Enabled: enabled}); err != nil {
		t.Fatal(err)
	}
	if fields == nil {
		return
	}
	if err := d.Stats.SaveAPI(id, fields); err != nil {
		t.Fatal(err)
	}
}

// standingOf returns each tracker's entry as an app gets it, keyed by id.
func standingOf(t *testing.T, d *Deps) map[string]map[string]any {
	t.Helper()
	var out struct {
		GeneratedAt int64            `json:"generated_at"`
		Trackers    []map[string]any `json:"trackers"`
	}
	if err := json.Unmarshal([]byte(getJSON(t, d, "/api/standing")), &out); err != nil {
		t.Fatal(err)
	}
	if out.GeneratedAt == 0 {
		t.Error("no generated_at")
	}
	byID := map[string]map[string]any{}
	for _, tr := range out.Trackers {
		byID[tr["id"].(string)] = tr
	}
	return byID
}

// The whole entry, so that a field added by accident fails here: this shape is
// one other apps build on.
func TestStandingShape(t *testing.T) {
	d := standingDeps(t)
	addStanding(t, d, "a", "https://quietharbor.invalid", true, map[string]any{
		"username": "alice", "group": "captain", "uploaded": "2.00 TiB", "downloaded": "1.00 TiB", "ratio": "2.0",
		"buffer": "4.00 TiB", "seed_size": "512 GiB", "seeding": 10, "unread_mail": true,
	})
	now := time.Now().UTC()
	for i, gib := range []float64{1948, 1998, 2048} {
		if err := d.DB.RecordDaily("a", now.AddDate(0, 0, i-2), map[string]float64{"uploaded": gib}); err != nil {
			t.Fatal(err)
		}
	}
	got := standingOf(t, d)["a"]
	if at, _ := got["updated_at"].(float64); now.Unix()-int64(at) > 60 {
		t.Errorf("updated_at = %v, want now", got["updated_at"])
	}
	delete(got, "updated_at")
	want := map[string]any{
		"id": "a", "name": "My a", "abbr": "QH", "status": "unknown",
		"hosts":        []any{"quietharbor.invalid", "harbor-mirror.invalid", "oldharbor.invalid"},
		"uploaded_gib": 2048.0, "downloaded_gib": 1024.0, "ratio": 2.0, "buffer_gib": 4096.0, "seed_size_gib": 512.0,
		"uploaded_gib_per_day": 50.0,
		"rank": map[string]any{"name": "captain", "min_ratio": 1.5,
			"perks": map[string]any{"freeleech": 100.0, "upload_multiplier": 2.0, "hnr_immune": true},
			"style": map[string]any{"color": "#e5c07b", "icon": "fas fa-ship", "sparkle": true}},
		"rules": map[string]any{"min_ratio": 0.4, "min_seed_days": 3.0, "min_seed_hours_per_gib": 5.0,
			"min_seed_hours_over_gib": 10.0, "max_seed_days": 21.0, "seed_exempt_ratio": 1.0},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("entry:\n got %v\nwant %v", got, want)
	}
}

// What isn't known is left out: a perk that is only a label, or whose value is
// wrong, isn't a perk the rank is known to have, and nothing says "no". Nor is
// a look only Yata's own page can show.
func TestStandingLeavesOutTheUnknown(t *testing.T) {
	d := standingDeps(t)
	addStanding(t, d, "label", "https://quietharbor.invalid", true, map[string]any{"group": "Deckhand"})
	addStanding(t, d, "half", "https://quietharbor.invalid", true, map[string]any{"group": "Bosun"})
	addStanding(t, d, "odd", "https://quietharbor.invalid", true, map[string]any{"group": "Stowaway"})
	addStanding(t, d, "nodef", "https://unknown.invalid", true, map[string]any{"group": "User", "downloaded": "0 B", "ratio": "Infinity"})
	addStanding(t, d, "fresh", "https://driftwood.invalid", true, nil)
	addStanding(t, d, "off", "https://quietharbor.invalid", false, map[string]any{"uploaded": "1.00 GiB"})
	got := standingOf(t, d)
	for id, tr := range got {
		delete(tr, "goal") // a requirement not met yet says so
		if body, _ := json.Marshal(tr); strings.Contains(string(body), "null") || strings.Contains(string(body), "false") {
			t.Errorf("%s says null or false: %s", id, body)
		}
	}
	for id, want := range map[string]any{
		"label": map[string]any{"name": "Deckhand"},
		"half":  map[string]any{"name": "Bosun", "min_ratio": 0.8, "perks": map[string]any{"freeleech": 50.0}},
		"odd":   map[string]any{"name": "Stowaway"},
		"nodef": map[string]any{"name": "User"},
		"fresh": nil,
	} {
		if rank := got[id]["rank"]; !reflect.DeepEqual(rank, want) {
			t.Errorf("%s: rank = %v, want %v", id, rank, want)
		}
	}
	if r := got["nodef"]["rules"]; r != nil {
		t.Errorf("a tracker without a definition has rules %v", r)
	}
	if _, ok := got["nodef"]["ratio"]; ok {
		t.Errorf("an endless ratio was sent: %v", got["nodef"])
	}
	if r, want := got["fresh"]["rules"], (map[string]any{"ratioless": true}); !reflect.DeepEqual(r, want) {
		t.Errorf("rules = %v, want %v", r, want)
	}
	if at := got["fresh"]["updated_at"]; at != 0.0 {
		t.Errorf("never read, updated_at = %v, want 0", at)
	}
	if s := got["off"]["status"]; s != "disabled" {
		t.Errorf("disabled tracker's status = %v", s)
	}
}

// The ratio to keep is the one the tracker reports for the account, where it
// does. Then the tracker isn't ratioless, whatever its definition says.
func TestStandingUsesTheReportedRatio(t *testing.T) {
	d := standingDeps(t)
	addStanding(t, d, "own", "https://quietharbor.invalid", true, map[string]any{"required_ratio": 0.6})
	addStanding(t, d, "both", "https://driftwood.invalid", true, map[string]any{"required_ratio": 0.5})
	got := standingOf(t, d)
	if r := got["own"]["rules"].(map[string]any); r["min_ratio"] != 0.6 {
		t.Errorf("min_ratio = %v, want the reported 0.6", r["min_ratio"])
	}
	if r, want := got["both"]["rules"], (map[string]any{"min_ratio": 0.5}); !reflect.DeepEqual(r, want) {
		t.Errorf("rules = %v, want %v", r, want)
	}
}

// Every number standing shares with the summary is the same number.
func TestStandingAgreesWithTheSummary(t *testing.T) {
	d := standingDeps(t)
	addStanding(t, d, "a", "https://quietharbor.invalid", true, map[string]any{
		"group": "Captain", "uploaded": "1.40 TiB", "downloaded": "333.33 GiB", "ratio": 4.3, "buffer": "3.2 TiB", "seed_size": "900 GB"})
	addStanding(t, d, "b", "https://driftwood.invalid", false, map[string]any{"uploaded": "12 GiB"})
	var sum struct {
		Trackers []map[string]any `json:"trackers"`
	}
	if err := json.Unmarshal([]byte(getJSON(t, d, "/api/summary")), &sum); err != nil {
		t.Fatal(err)
	}
	standing := standingOf(t, d)
	rank, _ := standing["a"]["rank"].(map[string]any)
	if s := sum.Trackers[0]["group_style"]; s == nil || !reflect.DeepEqual(s, rank["style"]) {
		t.Errorf("the rank's look: standing %v, summary %v", rank["style"], s)
	}
	for _, s := range sum.Trackers {
		for _, f := range []string{"name", "abbr", "status", "updated_at", "uploaded_gib", "downloaded_gib", "ratio", "buffer_gib", "seed_size_gib"} {
			if got := standing[s["id"].(string)][f]; got != s[f] {
				t.Errorf("%s %s: standing %v, summary %v", s["id"], f, got, s[f])
			}
		}
	}
}

// A token made before this endpoint existed doesn't reach it until it is given
// that access.
func TestStandingNeedsItsOwnAccess(t *testing.T) {
	d := testDeps(t)
	const token = "yata_0123456789012345678901234567890123456789"
	if err := d.DB.CreateAPIToken(store.APIToken{ID: "old", Name: "Old", Hash: hashToken(token), Access: "summary,highlights,history"}); err != nil {
		t.Fatal(err)
	}
	if code, body := tokenCall(d, "GET", "/api/standing", token, ""); code != 403 {
		t.Errorf("an older token reached /api/standing: %d %s", code, body)
	}
	if code, body := tokenCall(d, "PATCH", "/api/tokens/old", "", `{"access":["summary","standing"]}`); code != 200 {
		t.Fatalf("give access: %d %s", code, body)
	}
	if code, _ := tokenCall(d, "GET", "/api/standing", token, ""); code != 200 {
		t.Errorf("a token given standing: %d", code)
	}
}
