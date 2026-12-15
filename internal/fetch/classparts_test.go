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
)

// gradeRegistry writes a made-up custom def whose rank comes in two parts
// (class_fields) and whose quest share is a percent field.
func gradeRegistry(t *testing.T, baseURL string) *defs.Registry {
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
		"schema_version":1,"key":"lantern","name":"Lantern","abbr":"LT",
		"url":%q,"type":"custom",
		"api":{
			"path":"/api/me","auth_method":"api_key_header",
			"field_map":{"name":"username"},
			"class_fields":["grade.tier","grade.level"],
			"class_map":{"copper 1":"Copper I","silver 2":"Silver II"},
			"percent_fields":{"tree_percent":["quests.done","quests.total"]}
		}
	}`, baseURL)
	if err := os.WriteFile(filepath.Join(dir, "types", "custom.json"), []byte(typeJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "trackers", "lantern.json"), []byte(trackerJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := defs.Load(dir)
	if err != nil {
		t.Fatalf("defs.Load: %v", err)
	}
	return reg
}

func TestClassFieldsAndPercentFields(t *testing.T) {
	cases := []struct {
		name, body  string
		wantGroup   any // nil: no group
		wantPercent any // nil: no percent
	}{
		{"parts joined and mapped, percent rounded down",
			`{"name":"alice","grade":{"tier":"silver","level":2},"quests":{"done":29,"total":40}}`,
			"Silver II", 72},
		{"an exact threshold is met",
			`{"name":"alice","grade":{"tier":"copper","level":1},"quests":{"done":34,"total":40}}`,
			"Copper I", 85},
		{"a decimal part is not floored a point short",
			`{"name":"alice","grade":{"tier":"copper","level":1},"quests":{"done":0.29,"total":1}}`,
			"Copper I", 29},
		{"the same share as whole numbers in strings",
			`{"name":"alice","grade":{"tier":"copper","level":1},"quests":{"done":"29","total":"100"}}`,
			"Copper I", 29},
		{"a missing part gives no rank",
			`{"name":"alice","grade":{"tier":"silver"},"quests":{"done":0,"total":40}}`,
			nil, 0},
		{"a value not in the map gives no rank; a zero whole no percent",
			`{"name":"alice","grade":{"tier":"gold","level":1},"quests":{"done":0,"total":0}}`,
			nil, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, tc.body)
			}))
			defer ts.Close()
			data, ferr := NewClient(gradeRegistry(t, ts.URL), "").Fetch(models.Tracker{URL: ts.URL, Type: "custom", APIKey: "k"})
			if ferr != nil {
				t.Fatalf("Fetch: %v", ferr)
			}
			if got, ok := data["group"]; tc.wantGroup == nil && ok {
				t.Errorf("group = %v, want none", got)
			} else if tc.wantGroup != nil && got != tc.wantGroup {
				t.Errorf("group = %v, want %v", got, tc.wantGroup)
			}
			if got, ok := data["tree_percent"]; tc.wantPercent == nil && ok {
				t.Errorf("tree_percent = %v, want none", got)
			} else if tc.wantPercent != nil && got != tc.wantPercent {
				t.Errorf("tree_percent = %v (%T), want %v", got, got, tc.wantPercent)
			}
		})
	}
}
