package defs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeDefs lays out a defs folder: files maps "types/x.json" or
// "trackers/t.json" to their JSON. Folders named in dirs are created even when
// empty.
func writeDefs(t *testing.T, dirs []string, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

const plainType = `{"schema_version":1,"key":"plain","label":"Plain","api":{"kind":"unit3d"}}`

// A defs folder that is missing or has nothing usable in it used to load as an
// empty registry, and every tracker then failed for reasons that never
// mentioned the definitions.
func TestDefsFolderMustBeComplete(t *testing.T) {
	cases := []struct {
		name  string
		dirs  []string
		files map[string]string
		want  string
	}{
		{"no folder at all", nil, nil, "no types directory"},
		{"no trackers folder", []string{"types"}, map[string]string{"types/plain.json": plainType}, "no trackers directory"},
		{"types is a file", []string{"trackers"}, map[string]string{"types": "x"}, "types is not a directory"},
		{"no type files", []string{"types", "trackers"}, nil, "no type definitions"},
		{"every type broken", []string{"types", "trackers"},
			map[string]string{"types/bad.json": `{"key":"bad","label":"Bad","api":{"kind":"nope"}}`},
			`bad.json: api.kind must be one of`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := writeDefs(t, tc.dirs, tc.files)
			if tc.dirs == nil && tc.files == nil {
				root = filepath.Join(root, "missing")
			}
			_, err := Load(root)
			if err == nil {
				t.Fatal("Load succeeded")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Load error = %q, want it to mention %q", err, tc.want)
			}
		})
	}

	// Types and an empty trackers folder is a working, if bare, set.
	if _, err := Load(writeDefs(t, []string{"types", "trackers"}, map[string]string{"types/plain.json": plainType})); err != nil {
		t.Errorf("types with no tracker defs: %v", err)
	}
}

// A custom API is checked as the fetch will use it: the type's block with the
// tracker def's merged over it. An auth_method the fetcher doesn't know, or
// one missing what it needs, would send a request with no usable credentials.
func TestCustomAPIAuthIsCheckedAsResolved(t *testing.T) {
	// A family whose type gives the path and fields but leaves auth to each
	// member, and one whose type is complete.
	partial := `{"schema_version":1,"key":"fam","label":"Fam","api":{"kind":"custom"},
		"custom_api":{"field_map":{"a":"uploaded"}}}`
	complete := `{"schema_version":1,"key":"whole","label":"Whole","api":{"kind":"custom"},
		"custom_api":{"path":"/api","auth_method":"session_cookie","cookie_name":"sid"}}`
	tracker := func(key, typ, api string) string {
		s := `{"schema_version":1,"key":"` + key + `","name":"N","url":"https://` + key + `.example","type":"` + typ + `"`
		if api != "" {
			s += `,"api":` + api
		}
		return s + `}`
	}
	files := map[string]string{
		"types/plain.json": plainType,
		"types/fam.json":   partial,
		"types/whole.json": complete,
		// Refused:
		"trackers/typo.json":      tracker("typo", "fam", `{"path":"/u","auth_method":"api_key_heder"}`),
		"trackers/noauth.json":    tracker("noauth", "fam", `{"path":"/u"}`),
		"trackers/nocookie.json":  tracker("nocookie", "fam", `{"path":"/u","auth_method":"session_cookie"}`),
		"trackers/norpc.json":     tracker("norpc", "whole", `{"auth_method":"api_key_json_rpc"}`),
		"trackers/novalue.json":   tracker("novalue", "fam", `{"path":"/u","auth_method":"api_key_header","success_field":"ok"}`),
		"trackers/plaintypo.json": tracker("plaintypo", "plain", `{"auth_method":"cookie"}`),
		"trackers/badaction.json": tracker("badaction", "plain", `{"ajax_actions":["progress&userid=1"]}`),
		"trackers/badverb.json":   tracker("badverb", "fam", `{"path":"/u","auth_method":"api_key_header_raw","method":"PUT"}`),
		// Loaded:
		"trackers/member.json":   tracker("member", "fam", `{"path":"/u","auth_method":"api_key_query"}`),
		"trackers/inherits.json": tracker("inherits", "whole", ""),
		"trackers/rpc.json":      tracker("rpc", "whole", `{"auth_method":"api_key_json_rpc","json_rpc_method":"user.get"}`),
		"trackers/action.json":   tracker("action", "plain", `{"ajax_actions":["class_progress"]}`),
		"trackers/hinted.json":   tracker("hinted", "plain", `{"api_key_hint":"Settings → API"}`),
		"trackers/posted.json":   tracker("posted", "fam", `{"path":"/u","auth_method":"api_key_header_raw","method":"POST"}`),
	}
	r, err := Load(writeDefs(t, []string{"types", "trackers"}, files))
	if err != nil {
		t.Fatal(err)
	}
	refused := map[string]string{
		"typo":      "api.auth_method must be one of",
		"noauth":    "api.auth_method is required",
		"nocookie":  "api.cookie_name is required",
		"norpc":     "api.json_rpc_method is required",
		"novalue":   "api.success_value is required",
		"plaintypo": "api.auth_method must be one of",
		"badverb":   "api.method must be GET or POST",
		"badaction": "api.ajax_actions must be plain action names",
	}
	for key, want := range refused {
		if _, ok := r.Tracker(key); ok {
			t.Errorf("%s loaded", key)
		}
		if !hasIssue(r, key+".json", want) {
			t.Errorf("%s: no load issue with %q: %+v", key, want, r.Issues())
		}
	}
	for _, key := range []string{"member", "inherits", "rpc", "action", "hinted", "posted"} {
		if _, ok := r.Tracker(key); !ok {
			t.Errorf("%s was skipped: %+v", key, r.Issues())
		}
	}

	// A type whose block has a path is used as it stands by trackers without
	// a def, so it is checked whole.
	typeOnly := `{"schema_version":1,"key":"bare","label":"Bare","api":{"kind":"custom"},"custom_api":{"path":"/api"}}`
	r, err = Load(writeDefs(t, []string{"types", "trackers"}, map[string]string{
		"types/plain.json": plainType, "types/bare.json": typeOnly,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Type("bare"); ok {
		t.Error("a type with a path and no auth_method loaded")
	}
	if !hasIssue(r, "bare.json", "custom_api.auth_method is required") {
		t.Errorf("no issue for the type: %+v", r.Issues())
	}
}

// Mistakes a def survives are listed as warnings: the def still loads.
func TestDefMistakesAreWarned(t *testing.T) {
	typ := `{"schema_version":2,"key":"plain","label":"Plain","api":{"kind":"unit3d"},
		"last_updated":"2026-1-5","scrape":{"identify":"agent"}}`
	tr := `{"schema_version":1,"key":"t","name":"T","url":"https://t.example","type":"plain",
		"last_updated":"2026-13-01",
		"approved_by":{"name":"alice","date":"yesterday","status":"aproved"},
		"retired":{"date":"2026/06/01"},
		"scrape":{"identify":"headers"}}`
	r, err := Load(writeDefs(t, []string{"types", "trackers"}, map[string]string{
		"types/plain.json": typ, "trackers/t.json": tr,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Tracker("t"); !ok {
		t.Fatal("the tracker def was skipped")
	}
	if _, ok := r.Type("plain"); !ok {
		t.Fatal("the type was skipped")
	}
	want := map[string][]string{
		"plain.json": {"schema_version 2", `last_updated must be a date as YYYY-MM-DD, got "2026-1-5"`, `scrape.identify must be ua, header or none, got "agent"`},
		"t.json": {`last_updated must be a date as YYYY-MM-DD, got "2026-13-01"`, `approved_by.date must be a date`,
			`approved_by.status must be`, `retired.date must be a date`, `scrape.identify must be ua, header or none, got "headers"`},
	}
	for file, msgs := range want {
		for _, msg := range msgs {
			found := false
			for _, is := range r.Issues() {
				if is.File == file && is.Warning && strings.Contains(is.Error, msg) {
					found = true
				}
			}
			if !found {
				t.Errorf("%s: no warning with %q", file, msg)
			}
		}
	}
	for _, is := range r.Issues() {
		if !is.Warning {
			t.Errorf("an error, not a warning: %+v", is)
		}
	}

	// Well-formed values stay silent.
	good := `{"schema_version":1,"key":"t","name":"T","url":"https://t.example","type":"plain",
		"last_updated":"2026-12-09","approved_by":{"name":"alice","date":"2026-12-01"},
		"scrape":{"identify":"header"}}`
	r, err = Load(writeDefs(t, []string{"types", "trackers"}, map[string]string{
		"types/plain.json": plainType, "trackers/t.json": good,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if issues := r.Issues(); len(issues) > 0 {
		t.Errorf("issues for a clean def: %+v", issues)
	}
}

// A required_fields value the form doesn't know makes nothing required: a
// misspelt join_date would leave account-age tracking without its date and
// say nothing. Each place the list is read is checked.
func TestUnknownRequiredFieldsAreWarned(t *testing.T) {
	typ := `{"schema_version":1,"key":"plain","label":"Plain","api":{"kind":"unit3d","required_fields":["join_dae","join_dae"]},
		"custom_api":{"required_fields":["usrname"]}}`
	tr := `{"schema_version":1,"key":"t","name":"T","url":"https://t.example","type":"plain",
		"api":{"required_fields":["join_date","sesion_cookie"]}}`
	r, err := Load(writeDefs(t, []string{"types", "trackers"}, map[string]string{
		"types/plain.json": typ, "trackers/t.json": tr,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Tracker("t"); !ok {
		t.Fatalf("the tracker def was skipped: %+v", r.Issues())
	}
	want := map[string][]string{
		"plain.json": {`api.required_fields: "join_dae"`, `custom_api.required_fields: "usrname"`},
		"t.json":     {`api.required_fields: "sesion_cookie"`},
	}
	for file, msgs := range want {
		for _, msg := range msgs {
			if !hasWarning(r, file, msg) {
				t.Errorf("%s: no warning with %q in %+v", file, msg, r.Issues())
			}
		}
	}
	repeated := 0
	for _, is := range r.Issues() {
		if strings.Contains(is.Error, `"join_date"`) {
			t.Errorf("a known value was warned about: %+v", is)
		}
		if strings.Contains(is.Error, `"join_dae"`) {
			repeated++
		}
	}
	if repeated != 1 {
		t.Errorf("a value listed twice was warned about %d times, want once: %+v", repeated, r.Issues())
	}
}

// A second rank that can never show is warned about; the def still loads.
func TestSecondRankMistakesAreWarned(t *testing.T) {
	tracker := func(sr string) string {
		return `{"schema_version":1,"key":"t","name":"T","url":"https://t.example","type":"plain","second_rank":` + sr + `}`
	}
	r, err := Load(writeDefs(t, []string{"types", "trackers"}, map[string]string{
		"types/plain.json": plainType,
		"trackers/t.json":  tracker(`{"field":" ","values":[{"match":"ok"},{"match":"","name":"Lost"}]}`),
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Tracker("t"); !ok {
		t.Fatalf("the tracker def was skipped: %+v", r.Issues())
	}
	for _, msg := range []string{"second_rank.field is empty", "second_rank.values[1].match is empty"} {
		if !hasWarning(r, "t.json", msg) {
			t.Errorf("no warning with %q in %+v", msg, r.Issues())
		}
	}
	// A type's second rank is checked the same way.
	rt, err := Load(writeDefs(t, []string{"types", "trackers"}, map[string]string{
		"types/plat.json": `{"schema_version":1,"key":"plat","label":"Plat","api":{"kind":"unit3d"},"second_rank":{"field":""}}`,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !hasWarning(rt, "plat.json", "second_rank.field is empty") {
		t.Errorf("no warning for the type's empty field: %+v", rt.Issues())
	}
	if hasWarning(r, "t.json", "values[0]") {
		t.Errorf("a value with a match was warned about: %+v", r.Issues())
	}

	r, err = Load(writeDefs(t, []string{"types", "trackers"}, map[string]string{
		"types/plain.json": plainType,
		"trackers/t.json": tracker(`{"field":"class","label":"Class","before_rank":true,
			"values":[{"match":"night_owl","name":"Night Owl","style":{"color":"#3b82f6","icon":"fas fa-moon"}}]}`),
	}))
	if err != nil {
		t.Fatal(err)
	}
	if issues := r.Issues(); len(issues) > 0 {
		t.Errorf("issues for a clean second rank: %+v", issues)
	}
	td, _ := r.Tracker("t")
	sr := td.SecondRank
	if sr == nil || sr.Field != "class" || sr.Label != "Class" || !sr.BeforeRank || len(sr.Values) != 1 ||
		sr.Values[0].Name != "Night Owl" || sr.Values[0].Style.Icon != "fas fa-moon" {
		t.Errorf("second_rank read as %+v", sr)
	}
}

func TestClassFieldsAndPercentFieldsAreChecked(t *testing.T) {
	const custom = `{"schema_version":1,"key":"custom","label":"Custom API","api":{"kind":"custom"}}`
	tracker := func(api string) string {
		return `{"schema_version":1,"key":"t","name":"T","url":"https://t.example","type":"custom",
			"api":{"path":"/api/me","auth_method":"api_key_header",` + api + `}}`
	}
	r, err := Load(writeDefs(t, []string{"types", "trackers"}, map[string]string{
		"types/custom.json": custom,
		"trackers/t.json": tracker(`"class_field":"rank","class_fields":["grade.tier","grade.level"],
			"class_map":{"copper 1":"Copper I"},"percent_fields":{"share":["quests.done"]}`),
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Tracker("t"); !ok {
		t.Fatalf("the tracker def was skipped: %+v", r.Issues())
	}
	for _, msg := range []string{"api.class_field is ignored", "api.percent_fields.share has 1 paths"} {
		if !hasWarning(r, "t.json", msg) {
			t.Errorf("no warning with %q in %+v", msg, r.Issues())
		}
	}

	r, err = Load(writeDefs(t, []string{"types", "trackers"}, map[string]string{
		"types/custom.json": custom,
		"trackers/t.json": tracker(`"class_fields":["grade.tier","grade.level"],
			"class_map":{"copper 1":"Copper I"},"percent_fields":{"share":["quests.done","quests.total"]}`),
	}))
	if err != nil {
		t.Fatal(err)
	}
	if issues := r.Issues(); len(issues) > 0 {
		t.Errorf("issues for clean class_fields and percent_fields: %+v", issues)
	}
	td, _ := r.Tracker("t")
	got := strings.Join(canonicalFieldsOf(td.API), ",")
	if !strings.Contains(got, "group") || !strings.Contains(got, "share") {
		t.Errorf("reported fields %q lack group or share", got)
	}
}

func hasWarning(r *Registry, file, msg string) bool {
	for _, is := range r.Issues() {
		if is.File == file && is.Warning && strings.Contains(is.Error, msg) {
			return true
		}
	}
	return false
}
