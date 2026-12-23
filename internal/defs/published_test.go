package defs

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/Yata-Dash/Yata-Dash/internal/defbundle"
)

const softType = `{"schema_version":1,"key":"soft","label":"Soft","api":{"kind":"none"}}`

// tracker is a made-up definition; more is added to it, e.g. `,"abbr":"X"`.
func tracker(key, more string) string {
	return fmt.Sprintf(`{"schema_version":1,"key":%q,"name":%q,"url":"https://%s.example","type":"soft"%s}`, key, "The "+key, key, more)
}

type fileset map[string]string

// installed writes a definitions folder, with soft as its only type unless
// files says otherwise.
func installed(t *testing.T, files fileset) *Registry {
	t.Helper()
	dir := t.TempDir()
	for _, sub := range []string{"types", "trackers", "pathways"} {
		if err := os.Mkdir(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	all := fileset{"types/soft.json": softType}
	for p, body := range files {
		all[p] = body
	}
	for p, body := range all {
		if err := os.WriteFile(filepath.Join(dir, p), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// bundleOf publishes files, with the given earlier versions of each path.
func bundleOf(files fileset, older map[string][]string) *defbundle.Bundle {
	b := &defbundle.Bundle{Files: map[string]string{"types/soft.json": softType}, Older: map[string][]string{}}
	for p, body := range files {
		b.Files[p] = body
	}
	for p, bodies := range older {
		for _, body := range bodies {
			b.Older[p] = append(b.Older[p], defbundle.ID([]byte(body)))
		}
	}
	return b
}

// use lays a bundle over r, and returns what Preview said it would do.
func use(t *testing.T, r *Registry, b *defbundle.Bundle) Changes {
	t.Helper()
	before := r.Trackers()
	c, err := r.Preview(b)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(r.Trackers(), before) || r.Published() != nil {
		t.Fatal("Preview changed the definitions in use")
	}
	if err := r.Use(b); err != nil {
		t.Fatal(err)
	}
	if after, err := r.Preview(b); err != nil || after.Any() {
		t.Errorf("the same bundle again would still change %+v (%v)", after, err)
	}
	return c
}

func abbr(t *testing.T, r *Registry, key string) string {
	t.Helper()
	td, ok := r.Tracker(key)
	if !ok {
		return "(none)"
	}
	return td.Abbr
}

func TestPublishedReplacesOnlyWhatWePublished(t *testing.T) {
	v1, v2, v3 := tracker("a", `,"abbr":"1"`), tracker("a", `,"abbr":"2"`), tracker("a", `,"abbr":"3"`)
	b := bundleOf(fileset{"trackers/a.json": v3}, map[string][]string{"trackers/a.json": {v1, v2}})
	for name, c := range map[string]struct {
		installed, want string
		change          Changes
	}{
		"an earlier version":            {v1, "3", Changes{Trackers: []TrackerChange{{Name: "The a", Change: "changed"}}}},
		"the same version":              {v3, "3", Changes{}},
		"one the user edited, or newer": {tracker("a", `,"abbr":"mine"`), "mine", Changes{Kept: []string{"The a"}}},
	} {
		r := installed(t, fileset{"trackers/a.json": c.installed})
		if got := use(t, r, b); !reflect.DeepEqual(got, c.change) {
			t.Errorf("%s: changes %+v, want %+v", name, got, c.change)
		}
		if got := abbr(t, r, "a"); got != c.want {
			t.Errorf("%s: %q in use, want %q", name, got, c.want)
		}
		if on, _ := os.ReadFile(filepath.Join(r.dir, "trackers", "a.json")); string(on) != c.installed {
			t.Errorf("%s: the installed file was written to", name)
		}
		// A reload keeps it, and nil goes back to what is installed.
		if err := r.Reload(); err != nil || abbr(t, r, "a") != c.want {
			t.Errorf("%s: after a reload %q (%v), want %q", name, abbr(t, r, "a"), err, c.want)
		}
		if err := r.Use(nil); err != nil || defbundle.ID([]byte(c.installed)) != r.ids["trackers/a"] {
			t.Errorf("%s: Use(nil) doesn't go back to the installed one (%v)", name, err)
		}
	}
}

// A checkout on Windows has other line endings than the published files.
func TestPublishedIgnoresLineEndings(t *testing.T) {
	lf := strings.ReplaceAll(tracker("a", `,"abbr":"1"`), ",", ",\n")
	crlf := strings.ReplaceAll(lf, "\n", "\r\n")
	r := installed(t, fileset{"trackers/a.json": crlf})
	c := use(t, r, bundleOf(fileset{"trackers/a.json": tracker("a", `,"abbr":"2"`)}, map[string][]string{"trackers/a.json": {lf}}))
	if abbr(t, r, "a") != "2" || len(c.Kept) > 0 {
		t.Errorf("%q in use, kept %v; want the published one", abbr(t, r, "a"), c.Kept)
	}
}

func TestPublishedAddsAndRemoves(t *testing.T) {
	gone, edited := tracker("gone", ""), tracker("edited", `,"abbr":"mine"`)
	oldType := `{"schema_version":1,"key":"old","label":"Old","api":{"kind":"none"}}`
	olderType := `{"schema_version":1,"key":"older","label":"Older","api":{"kind":"no longer known"}}`
	r := installed(t, fileset{
		"trackers/gone.json": gone, "trackers/edited.json": edited, "trackers/own.json": tracker("own", ""),
		"types/old.json": oldType, "types/older.json": olderType,
		// The user's own, for a site that has been published since.
		"trackers/myb.json": strings.Replace(tracker("myb", ""), "https://myb.example", "https://b.example/", 1),
	})
	c := use(t, r, bundleOf(
		fileset{"trackers/new.json": tracker("new", ""), "trackers/b.json": tracker("b", "")},
		map[string][]string{"trackers/gone.json": {gone}, "trackers/edited.json": {tracker("edited", "")}, "types/old.json": {oldType}, "types/older.json": {olderType}},
	))
	want := Changes{
		Trackers: []TrackerChange{{Name: "The new", Change: "added"}, {Name: "The gone", Change: "removed"}},
		Kept:     []string{"The b"},
	}
	if !reflect.DeepEqual(c, want) {
		t.Errorf("changes %+v, want %+v", c, want)
	}
	var keys []string
	for _, td := range r.Trackers() {
		keys = append(keys, td.Key)
	}
	if got := strings.Join(keys, " "); got != "edited myb new own" {
		t.Errorf("in use: %s", got)
	}
	if td, _ := r.TrackerByURL("https://b.example"); td.Key != "myb" {
		t.Errorf("b.example belongs to %q, want the user's own", td.Key)
	}
	if _, ok := r.Type("old"); !ok {
		t.Error("a type was taken away: the user's own definitions may need it")
	}
	if len(r.Issues()) > 0 {
		t.Errorf("issues %+v: a type we removed that no longer loads is nobody's to fix", r.Issues())
	}
}

// What this Yata doesn't understand it doesn't use: the installed one stays.
func TestPublishedForANewerYata(t *testing.T) {
	a1 := tracker("a", `,"abbr":"1"`)
	for name, body := range map[string]string{
		"a field it doesn't know":   tracker("a", `,"abbr":"2","from_the_future":true`),
		"a value it doesn't know":   tracker("a", `,"abbr":"2","scrape":{"identify":"telepathy"}`),
		"another schema version":    strings.Replace(tracker("a", `,"abbr":"2"`), `"schema_version":1`, `"schema_version":2`, 1),
		"a type it doesn't have":    strings.Replace(tracker("a", `,"abbr":"2"`), `"type":"soft"`, `"type":"other"`, 1),
		"a field with another form": tracker("a", `,"abbr":{"long":"2"}`),
	} {
		r := installed(t, fileset{"trackers/a.json": a1})
		c := use(t, r, bundleOf(
			fileset{"trackers/a.json": body, "trackers/new.json": strings.NewReplacer(`"a"`, `"new"`, "a.example", "new.example").Replace(body)},
			map[string][]string{"trackers/a.json": {a1}}))
		if got := abbr(t, r, "a"); got != "1" {
			t.Errorf("%s: %q in use, want the installed one", name, got)
		}
		if _, ok := r.Tracker("new"); ok {
			t.Errorf("%s: a new tracker was added with it", name)
		}
		if c.Any() || len(c.Held) != 2 {
			t.Errorf("%s: changes %+v, want nothing but two held", name, c)
		}
		if len(r.Issues()) > 0 {
			t.Errorf("%s: issues %+v, but nothing is wrong with what is in use", name, r.Issues())
		}
	}
}

// Trackers are tested with the type they were published with, so they wait
// with it.
func TestPublishedTypeForANewerYataHoldsItsTrackers(t *testing.T) {
	a1 := tracker("a", `,"abbr":"1"`)
	r := installed(t, fileset{"trackers/a.json": a1})
	c := use(t, r, bundleOf(fileset{
		"types/soft.json":     strings.Replace(softType, `"label"`, `"from_the_future":1,"label"`, 1),
		"types/other.json":    `{"schema_version":1,"key":"other","label":"Other","api":{"kind":"none"}}`,
		"trackers/a.json":     tracker("a", `,"abbr":"2"`),
		"trackers/other.json": strings.Replace(tracker("other", ""), `"type":"soft"`, `"type":"other"`, 1),
	}, map[string][]string{"trackers/a.json": {a1}, "types/soft.json": {softType}}))
	if got := abbr(t, r, "a"); got != "1" {
		t.Errorf("%q in use, want the installed one", got)
	}
	want := Changes{Trackers: []TrackerChange{{Name: "The other", Change: "added"}}, Types: []string{"Other"}, Held: []string{"Soft", "The a"}}
	if !reflect.DeepEqual(c, want) {
		t.Errorf("changes %+v, want %+v", c, want)
	}
}

// A changed type that a definition of the user's own doesn't load with stays as
// it was, with its trackers: theirs would be gone otherwise.
func TestPublishedTypeTheUsersDefinitionsDontLoadWith(t *testing.T) {
	custom := strings.Replace(softType, `"kind":"none"`, `"kind":"custom"`, 1) // needs an api in each tracker
	other := strings.Replace(softType, `"soft"`, `"other"`, 1)
	a1 := tracker("a", `,"abbr":"1"`)
	withAPI := func(abbr string) string {
		return tracker("a", `,"abbr":"`+abbr+`","api":{"path":"/me","auth_method":"api_key_header"}`)
	}
	published := bundleOf(fileset{
		"types/soft.json": custom, "types/other.json": strings.Replace(other, `"Soft"`, `"Newer"`, 1),
		"trackers/a.json":   withAPI("2"),
		"trackers/new.json": strings.NewReplacer(`"a"`, `"new"`, "The a", "The new", "a.example", "new.example").Replace(withAPI("")),
	}, map[string][]string{"trackers/a.json": {a1}, "types/soft.json": {softType}, "types/other.json": {other}})

	for name, c := range map[string]struct {
		own  string // the user's own definition
		want Changes
		abbr string
	}{
		"needs it": {tracker("mine", ""), Changes{Types: []string{"Newer"}, Needed: []string{"Soft", "The a", "The new"}}, "1"},
		"doesn't": {strings.Replace(tracker("mine", ""), `"type":"soft"`, `"type":"other"`, 1), Changes{Types: []string{"Newer", "Soft"},
			Trackers: []TrackerChange{{Name: "The a", Change: "changed"}, {Name: "The new", Change: "added"}}}, "2"},
	} {
		r := installed(t, fileset{"types/other.json": other, "trackers/a.json": a1, "trackers/mine.json": c.own})
		if got := use(t, r, published); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: changes %+v, want %+v", name, got, c.want)
		}
		if _, ok := r.Tracker("mine"); !ok || abbr(t, r, "a") != c.abbr || len(r.Issues()) > 0 {
			t.Errorf("%s: theirs loaded: %v; a is %q, want %q; issues %+v", name, ok, abbr(t, r, "a"), c.abbr, r.Issues())
		}
	}
}

func TestPublishedOptOuts(t *testing.T) {
	list := func(hosts ...string) string {
		var out []string
		for _, h := range hosts {
			out = append(out, fmt.Sprintf(`{"name":%q,"host":%q}`, h, h))
		}
		return "[" + strings.Join(out, ",") + "]"
	}
	for name, c := range map[string]struct {
		installed, published string
		older                []string
		out, not             []string
		change               Changes
	}{
		"one more":                           {list("a.example"), list("a.example", "b.example"), []string{list("a.example")}, []string{"a.example", "b.example"}, nil, Changes{OptOuts: []string{"b.example"}}},
		"one came back":                      {list("a.example"), list(), []string{list("a.example")}, nil, []string{"a.example"}, Changes{OptedIn: []string{"a.example"}}},
		"the installed list is newer":        {list("a.example", "c.example"), list("b.example"), []string{list()}, []string{"a.example", "b.example", "c.example"}, nil, Changes{OptOuts: []string{"b.example"}}},
		"no installed list":                  {"", list("b.example"), nil, []string{"b.example"}, nil, Changes{OptOuts: []string{"b.example"}}},
		"entries with something new in them": {list(), `[{"name":"b.example","host":"b.example","scope":"scraping"}]`, []string{list()}, []string{"b.example"}, nil, Changes{OptOuts: []string{"b.example"}}},
	} {
		files := fileset{}
		if c.installed != "" {
			files["optout.json"] = c.installed
		}
		r := installed(t, files)
		got := use(t, r, bundleOf(fileset{"optout.json": c.published}, map[string][]string{"optout.json": c.older}))
		if !reflect.DeepEqual(got, c.change) {
			t.Errorf("%s: changes %+v, want %+v", name, got, c.change)
		}
		for _, h := range c.out {
			if _, ok := r.OptOut("https://" + h); !ok {
				t.Errorf("%s: %s isn't opted out", name, h)
			}
		}
		for _, h := range c.not {
			if _, ok := r.OptOut("https://" + h); ok {
				t.Errorf("%s: %s is still opted out", name, h)
			}
		}
	}
}

func TestPublishedPathways(t *testing.T) {
	const path = "pathways/routes.json"
	v1, v2, mine := `{"schema_version":1,"routes":[]}`, `{"schema_version":1,"routes":[{"from":"A"}]}`, `{"schema_version":1,"routes":[{"from":"Mine"}]}`
	future := `{"schema_version":2,"routes":{}}`
	for name, c := range map[string]struct {
		installed, published, want string
		change                     Changes
	}{
		"an earlier version":  {v1, v2, v2, Changes{Pathways: true}},
		"none installed":      {"", v2, v2, Changes{Pathways: true}},
		"the user's own":      {mine, v2, mine, Changes{Kept: []string{"Pathways"}}},
		"for a newer Yata":    {v1, future, v1, Changes{Held: []string{"Pathways"}}},
		"newer, and none yet": {"", future, "", Changes{Held: []string{"Pathways"}}},
	} {
		files := fileset{}
		if c.installed != "" {
			files[path] = c.installed
		}
		r := installed(t, files)
		if got := use(t, r, bundleOf(fileset{path: c.published}, map[string][]string{path: {v1}})); !reflect.DeepEqual(got, c.change) {
			t.Errorf("%s: changes %+v, want %+v", name, got, c.change)
		}
		if got := string(r.Routes()); got != c.want {
			t.Errorf("%s: routes %q, want %q", name, got, c.want)
		}
	}
}

// A new address for a tracker's key is named, whichever field moves it.
func TestPreviewNamesANewAddress(t *testing.T) {
	custom := `{"schema_version":1,"key":"soft","label":"Soft","api":{"kind":"custom"}}`
	api := func(base, more string) string {
		return tracker("a", `,"api":{"path":"/me","auth_method":"api_key_header"`+base+`}`+more)
	}
	plain := api("", "")
	for name, c := range map[string]struct{ body, want string }{
		"another url":        {strings.Replace(plain, "https://a.example", "https://new.example", 1), "https://new.example"},
		"another API":        {api(`,"base_url":"https://api.example"`, ""), "https://api.example"},
		"a site that moved":  {api("", `,"moved_from":["https://was.example"]`), "https://a.example"},
		"no address changes": {api("", `,"abbr":"2"`), ""},
	} {
		r := installed(t, fileset{"types/soft.json": custom, "trackers/a.json": plain})
		got := use(t, r, bundleOf(fileset{"types/soft.json": custom, "trackers/a.json": c.body}, map[string][]string{"trackers/a.json": {plain}}))
		if want := (Changes{Trackers: []TrackerChange{{Name: "The a", Change: "changed", Address: c.want}}}); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, want %+v", name, got, want)
		}
	}
}

// A reload that waited for an update keeps the update.
func TestReloadBesideAnUpdate(t *testing.T) {
	r := installed(t, nil)
	first, second := bundleOf(nil, nil), bundleOf(nil, nil)
	for range 20 {
		if err := r.Use(first); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() { _ = r.Reload() })
		}
		if err := r.Use(second); err != nil {
			t.Fatal(err)
		}
		wg.Wait()
		if r.Published() != second {
			t.Fatal("a reload went back to the bundle from before the update")
		}
	}
}

func TestCheck(t *testing.T) {
	good := fileset{"trackers/a.json": tracker("a", ""), "optout.json": "[]", "pathways/routes.json": `{"schema_version":1}`}
	if err := Check(bundleOf(good, nil)); err != nil {
		t.Errorf("a clean bundle: %v", err)
	}
	for name, more := range map[string]fileset{
		"a misspelt field":       {"trackers/b.json": tracker("b", `,"abr":"B"`)},
		"a missing type":         {"trackers/b.json": strings.Replace(tracker("b", ""), `"type":"soft"`, `"type":"x"`, 1)},
		"the same key twice":     {"trackers/b.json": strings.Replace(tracker("a", ""), "a.example", "b.example", 1)},
		"the same address twice": {"trackers/b.json": strings.Replace(tracker("b", ""), "b.example", "a.example", 1)},
		"a broken type":          {"types/b.json": `{"schema_version":1}`},
		"a type with an address": {"types/b.json": `{"schema_version":1,"key":"b","label":"B","api":{"kind":"custom"},"custom_api":{"path":"/me","auth_method":"api_key_header","base_url":"https://b.example"}}`},
		"broken opt-outs":        {"optout.json": `{}`},
		"broken pathways":        {"pathways/routes.json": `[]`},
	} {
		files := fileset{}
		for p, body := range good {
			files[p] = body
		}
		for p, body := range more {
			files[p] = body
		}
		if err := Check(bundleOf(files, nil)); err == nil {
			t.Errorf("%s: passed", name)
		}
	}
}

// Every definition as it is now can be published.
func TestShippedDefsPassCheck(t *testing.T) {
	files := fileset{}
	for _, pattern := range []string{"types/*.json", "trackers/*.json", "pathways/*.json", "optout.json"} {
		names, err := filepath.Glob(filepath.Join("../../defs", pattern))
		if err != nil || len(names) == 0 {
			t.Fatalf("%s: %v, %v", pattern, names, err)
		}
		for _, name := range names {
			body, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			files[filepath.ToSlash(strings.TrimPrefix(name, filepath.Join("../../defs")+string(filepath.Separator)))] = string(body)
		}
	}
	b := bundleOf(files, nil)
	if len(b.Files) < 40 {
		t.Fatalf("only %d files", len(b.Files))
	}
	delete(b.Files, "types/soft.json") // bundleOf's own
	if err := Check(b); err != nil {
		t.Error(err)
	}
}
