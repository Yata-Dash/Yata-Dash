package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/Yata-Dash/Yata-Dash/internal/defs"
)

// Reloading the definitions re-reads the pathways data with them, and a file
// that can't be read leaves the data in use alone.
func TestReloadReadsPathways(t *testing.T) {
	d := testDeps(t)
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("types/soft.json", `{"schema_version":1,"key":"soft","label":"Soft","api":{"kind":"none"}}`)
	write("trackers/a.json", `{"schema_version":1,"key":"a","name":"A","url":"https://a.example","type":"soft"}`)
	var err error
	if d.Reg, err = defs.Load(dir); err != nil {
		t.Fatal(err)
	}
	LoadPathways(d)
	if d.Paths() != nil {
		t.Fatal("pathways data without a file for it")
	}

	reload := func() {
		t.Helper()
		rec := httptest.NewRecorder()
		reloadDefs(d)(rec, httptest.NewRequest(http.MethodPost, "/api/defs/reload", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("reload: %d %s", rec.Code, rec.Body)
		}
	}
	write("pathways/routes.json", `{"source":{"updated":"2026-12"},"routes":[{"from":"A","to":"B","active":true}]}`)
	reload()
	if d.Paths() == nil || d.Paths().Source.Updated != "2026-12" {
		t.Fatalf("the new file wasn't read: %+v", d.Paths())
	}
	write("pathways/routes.json", `{"source":`)
	reload()
	if d.Paths() == nil || d.Paths().Source.Updated != "2026-12" {
		t.Fatalf("a broken file took the data away: %+v", d.Paths())
	}
}
