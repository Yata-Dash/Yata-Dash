package api

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Yata-Dash/Yata-Dash/internal/defs"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

// movedDeps has one def, for a site now at new.example that was at old.example.
func movedDeps(t *testing.T) *Deps {
	t.Helper()
	dir := t.TempDir()
	for file, body := range map[string]string{
		"types/plain.json": `{"schema_version":1,"key":"plain","label":"Plain","api":{"kind":"unit3d"}}`,
		"trackers/madeup.json": `{"schema_version":1,"key":"madeup","name":"Made Up","abbr":"MU","type":"plain",
			"url":"https://new.example/","moved_from":["https://old.example"]}`,
	} {
		p := filepath.Join(dir, file)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	d := testDeps(t)
	reg, err := defs.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	d.Reg = reg
	return d
}

func wantTracker(t *testing.T, d *Deps, id, url, key, cookie string) {
	t.Helper()
	if tr, _ := d.Cfg.Tracker(id); tr.URL != url || tr.APIKey != key || tr.SessionCookie != cookie {
		t.Errorf("%s: at %q with key %q and cookie %q; want %q, %q, %q",
			id, tr.URL, tr.APIKey, tr.SessionCookie, url, key, cookie)
	}
}

// A tracker whose site has moved goes with it, credentials and all; any other
// stays where it is.
func TestMoveTrackers(t *testing.T) {
	d := movedDeps(t)
	addSecretTracker(t, d, "moved", "https://old.example")
	addSecretTracker(t, d, "other", "https://elsewhere.example")
	MoveTrackers(d)
	wantTracker(t, d, "moved", "https://new.example", storedTrackerKey, storedTrackerCookie)
	wantTracker(t, d, "other", "https://elsewhere.example", storedTrackerKey, storedTrackerCookie)

	// Its torrents still announce to the old address.
	if hosts := trackerSiteHosts(d, "https://new.example"); strings.Join(hosts, " ") != "new.example old.example" {
		t.Errorf("hosts = %v", hosts)
	}
}

// The old address arriving later ends up as the new one: from a form open
// since before the move, an import, or a tracker added by it.
func TestMovedAddressInARequest(t *testing.T) {
	d := movedDeps(t)
	addSecretTracker(t, d, "moved", "https://new.example")
	router := NewRouter(d)
	putTracker(t, router, "moved", `{"url":"https://old.example","expected_url":"https://old.example","api_key":"`+maskedKey+`","session_cookie":"`+maskedKey+`"}`)
	wantTracker(t, d, "moved", "https://new.example", storedTrackerKey, storedTrackerCookie)
	putTracker(t, router, "moved", `{"url":"https://old.example","expected_url":"https://old.example","api_key":"typed"}`)
	wantTracker(t, d, "moved", "https://new.example", "typed", storedTrackerCookie)

	if rec := postJSON(t, router, "/api/trackers", `{"url":"https://old.example/"}`); rec.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", rec.Code, rec.Body.String())
	}
	all := d.Cfg.Trackers()
	added := all[len(all)-1]
	if added.URL != "https://new.example" || added.Name != "Made Up" {
		t.Errorf("added %q at %q", added.Name, added.URL)
	}

	if err := d.Cfg.UpdateTracker("moved", func(tr *models.Tracker) { tr.URL = "https://old.example" }); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(d.Cfg.Path())
	if err != nil {
		t.Fatal(err)
	}
	if rec := postJSON(t, router, "/api/config/import", string(data)); rec.Code != http.StatusOK {
		t.Fatalf("import: %d %s", rec.Code, rec.Body.String())
	}
	wantTracker(t, d, "moved", "https://new.example", "typed", storedTrackerCookie)
}
