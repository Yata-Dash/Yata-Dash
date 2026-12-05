package fetch

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/Yata-Dash/Yata-Dash/internal/defs"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/parse"
)

// classProgressRegistry writes a UNIT3D tracker whose /api/user nests seed
// size and account age inside class-progress objects, and whose def reads
// them through path mappings in its api block (no path, so it stays UNIT3D).
func classProgressRegistry(t *testing.T, baseURL string) *defs.Registry {
	t.Helper()
	dir := t.TempDir()
	for _, sub := range []string{"types", "trackers"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	typeJSON := `{"schema_version":1,"key":"unit3d","label":"UNIT3D","api":{"kind":"unit3d"}}`
	trackerJSON := fmt.Sprintf(`{
		"schema_version":1,"key":"garden","name":"Garden","abbr":"GD",
		"url":%q,"type":"unit3d",
		"api":{
			"byte_fields":{
				"class.requirements.seed_size.have":"seed_size",
				"next_class.requirements.seed_size.have":"seed_size",
				"next_class.requirements.uploaded.have":"uploaded"},
			"age_fields":{
				"class.requirements.age.have":"join_date",
				"next_class.requirements.age.have":"join_date"}}
	}`, baseURL)
	if err := os.WriteFile(filepath.Join(dir, "types", "unit3d.json"), []byte(typeJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "trackers", "garden.json"), []byte(trackerJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := defs.Load(dir)
	if err != nil {
		t.Fatalf("defs.Load: %v", err)
	}
	return reg
}

// A UNIT3D def's path mappings read values the fork nests in /api/user, and
// fill only what the top level leaves out.
func TestFetchUnit3DNestedPathMappings(t *testing.T) {
	freezeNow(t, "2026-12-06T12:00:00Z")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{
			"username":"alice","group":"Twig","uploaded":1099511627776,"downloaded":1073741824,
			"ratio":"1024.00","seeding":3,
			"class":{"name":"Twig","automatic":true,
				"requirements":{"seed_size":{"min":1099511627776,"have":1449138801053,"met":true}}},
			"next_class":{"name":"Branch",
				"requirements":{"uploaded":{"min":2199023255552,"have":999,"met":false},
					"age":{"min":5184000,"have":1197786,"met":false}}}}`)
	}))
	defer ts.Close()

	c := NewClient(classProgressRegistry(t, ts.URL), "")
	data, ferr := c.Fetch(models.Tracker{URL: ts.URL, Type: "unit3d", APIKey: "k"})
	if ferr != nil {
		t.Fatalf("Fetch: %v", ferr)
	}
	if got, want := data["seed_size"], parse.BytesToSize(1449138801053); got != want {
		t.Errorf("seed_size = %v, want %v from the current class", got, want)
	}
	// 1197786 s (13d 20h 43m 6s) before noon on 6 December.
	if got := data["join_date"]; got != "2026-11-22" {
		t.Errorf("join_date = %v, want 2026-11-22 from the account age", got)
	}
	if got, want := data["uploaded"], parse.BytesToSize(1099511627776); got != want {
		t.Errorf("uploaded = %v, want the top-level %v, not the mapped one", got, want)
	}
	for _, k := range []string{"class", "next_class"} {
		if _, ok := data[k]; ok {
			t.Errorf("%s reached the stats as a nested object", k)
		}
	}
}

// When several paths name one field, the first present in sorted order wins,
// on every call: map order used to decide it.
func TestMapPathsFirstPresentPathWins(t *testing.T) {
	freezeNow(t, "2026-12-06T12:00:00Z")
	api := &defs.CustomAPI{
		AgeFields: map[string]string{
			"a.age": "join_date", // absent
			"b.age": "join_date", // zero: no date, so the next path is used
			"c.age": "join_date", // 10 days
			"d.age": "join_date", // 20 days
		},
		ByteFields: map[string]string{"c.size": "seed_size", "d.size": "seed_size"},
	}
	raw := map[string]any{
		"b": map[string]any{"age": 0.0},
		"c": map[string]any{"age": 864000.0, "size": 1024.0},
		"d": map[string]any{"age": 1728000.0, "size": 2048.0},
	}
	for range 50 {
		out, rawBytes := mapPaths(raw, api)
		if out["join_date"] != "2026-11-26" {
			t.Fatalf("join_date = %v, want 2026-11-26 from c.age", out["join_date"])
		}
		if out["seed_size"] != parse.BytesToSize(1024) || rawBytes["seed_size"] != 1024 {
			t.Fatalf("seed_size = %v (%d bytes), want c.size", out["seed_size"], rawBytes["seed_size"])
		}
	}
}
