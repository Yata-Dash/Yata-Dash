package api

import (
	"crypto/ed25519"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/defbundle"
	"github.com/Yata-Dash/Yata-Dash/internal/defs"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/store"
	"github.com/Yata-Dash/Yata-Dash/internal/version"
)

const (
	madeUpType = `{"schema_version":1,"key":"soft","label":"Soft","last_updated":"2099-01-01","api":{"kind":"none"}}`
	defA1      = `{"schema_version":1,"key":"a","name":"A","url":"https://a.example","type":"soft","last_updated":"2099-01-01"}`
	defA2      = `{"schema_version":1,"key":"a","name":"A","url":"https://new.example","moved_from":["https://a.example"],"type":"soft","last_updated":"2099-01-05"}`
	defB       = `{"schema_version":1,"key":"b","name":"B","url":"https://b.example","type":"soft","last_updated":"2099-01-03"}`
	routes1    = `{"schema_version":1,"source":{"updated":"2098-12"}}`
	routes2    = `{"schema_version":1,"source":{"updated":"2099-01"}}`
)

// published is a Yata with a made-up definitions folder, and a stand-in for the
// branch the definitions are published on.
type published struct {
	t     *testing.T
	d     *Deps
	dir   string // the definitions folder
	key   ed25519.PrivateKey
	files map[string]string // what the stand-in serves
	url   string
}

func newPublished(t *testing.T) *published {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	was := definitionKeys
	definitionKeys = []ed25519.PublicKey{pub}
	t.Cleanup(func() { definitionKeys = was })
	p := &published{t: t, d: testDeps(t), dir: t.TempDir(), key: priv, files: map[string]string{}}
	p.url, _ = repo(t, p.files)
	p.d.DefsFile = filepath.Join(t.TempDir(), defbundle.FileName)
	for path, body := range map[string]string{"types/soft.json": madeUpType, "trackers/a.json": defA1, "pathways/routes.json": routes1} {
		p.write(path, body)
	}
	p.start()
	return p
}

func (p *published) write(path, body string) {
	p.t.Helper()
	full := filepath.Join(p.dir, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
		p.t.Fatal(err)
	}
}

// start loads the definitions as main does.
func (p *published) start() {
	p.t.Helper()
	var err error
	if p.d.Reg, err = defs.Load(p.dir); err != nil {
		p.t.Fatal(err)
	}
	p.d.found.set(nil, nil, "")
	UsePublishedDefs(p.d)
	LoadPathways(p.d)
}

// bundle has a newer A, a new B, and newer pathways data.
func bundle(published string) defbundle.Bundle {
	at, err := time.Parse("2006-01-02", published)
	if err != nil {
		panic(err)
	}
	return defbundle.Bundle{
		App: version.Version, Commit: "c", Published: at,
		Files: map[string]string{"types/soft.json": madeUpType, "trackers/a.json": defA2, "trackers/b.json": defB, "pathways/routes.json": routes2, "optout.json": "[]"},
		Older: map[string][]string{"trackers/a.json": {defbundle.ID([]byte(defA1))}, "pathways/routes.json": {defbundle.ID([]byte(routes1))}},
	}
}

func (p *published) publish(b defbundle.Bundle) {
	p.t.Helper()
	file, err := defbundle.Seal(b, p.key)
	if err != nil {
		p.t.Fatal(err)
	}
	p.files["/"+defbundle.FileName] = string(file)
}

func (p *published) check() updateStatus {
	fetchPublishedDefs(p.d, p.url+"/"+defbundle.FileName)
	return buildStatus(p.d)
}

func (p *published) apply(want int) string {
	p.t.Helper()
	rec := httptest.NewRecorder()
	var shown int64
	if s := buildStatus(p.d).Definitions; s != nil {
		shown = s.Published
	}
	p.applyShown(rec, shown)
	if rec.Code != want {
		p.t.Fatalf("applying: %d %s, want %d", rec.Code, rec.Body, want)
	}
	return rec.Body.String()
}

func (p *published) applyShown(rec *httptest.ResponseRecorder, shown int64) {
	body := strings.NewReader(fmt.Sprintf(`{"published":%d}`, shown))
	applyDefinitions(p.d)(rec, httptest.NewRequest(http.MethodPost, "/api/updates/definitions", body))
}

func (p *published) has(key string) bool { _, ok := p.d.Reg.Tracker(key); return ok }

func TestDefinitionsUpdate(t *testing.T) {
	p := newPublished(t)
	if err := p.d.Cfg.AddTracker(models.Tracker{ID: "mine", Name: "A", URL: "https://a.example", Type: "soft", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	p.apply(http.StatusConflict) // nothing has been checked

	p.publish(bundle("2019-01-05"))
	s := p.check()
	if s.Definitions == nil || !s.Definitions.Available {
		t.Fatalf("status %+v", s.Definitions)
	}
	if got := describeChanges(s.Definitions.Changes); got != "1 new, 1 changed, pathways" {
		t.Errorf("changes: %s", got)
	}
	if s.Defs != (updateComponent{Current: "2099-01-01", Latest: "2099-01-05", Available: true}) ||
		s.Pathways != (updateComponent{Current: "2098-12", Latest: "2099-01", Available: true}) {
		t.Errorf("definitions %+v, pathways %+v", s.Defs, s.Pathways)
	}
	if p.has("b") || p.d.Paths().Source.Updated != "2098-12" {
		t.Error("a check alone changed what is in use")
	}
	if _, err := os.Stat(p.d.DefsFile); err == nil {
		t.Error("a check alone kept the file")
	}

	announceDefinitions(p.d, s)
	announceDefinitions(p.d, s)
	if p.unread() != 1 {
		t.Errorf("%d alerts for one file", p.unread())
	}

	p.apply(http.StatusOK)
	inUse := func(when string) {
		t.Helper()
		if !p.has("b") || p.d.Paths().Source.Updated != "2099-01" {
			t.Errorf("%s: not in use", when)
		}
	}
	inUse("after the click")
	if tr, _ := p.d.Cfg.Tracker("mine"); tr.URL != "https://new.example" {
		t.Errorf("a tracker that moved is still at %s", tr.URL)
	}
	if p.unread() != 0 {
		t.Error("the alert is still unread")
	}
	if s := buildStatus(p.d); s.Definitions.Available || s.Defs.Available || s.Pathways.Available || s.Defs.Current != "2099-01-05" {
		t.Errorf("afterwards: %+v, %+v, %+v", s.Definitions, s.Defs, s.Pathways)
	}
	rec := httptest.NewRecorder()
	reloadDefs(p.d)(rec, httptest.NewRequest(http.MethodPost, "/api/defs/reload", nil))
	inUse("after a reload")
	p.start()
	inUse("after a restart")
	if on, _ := os.ReadFile(filepath.Join(p.dir, "trackers", "a.json")); string(on) != defA1 {
		t.Error("the installed definitions were written to")
	}
}

// unread counts the unread notices.
func (p *published) unread() (n int) {
	p.t.Helper()
	alerts, _, err := p.d.DB.Alerts(store.AlertQuery{TrackerID: "app"})
	if err != nil {
		p.t.Fatal(err)
	}
	for _, a := range alerts {
		if a.ReadAt == 0 {
			n++
		}
	}
	return n
}

// A click uses the definitions whose changes were shown, or none.
func TestDefinitionsFoundSinceAreNotUsed(t *testing.T) {
	p := newPublished(t)
	p.publish(bundle("2019-01-05"))
	shown := p.check().Definitions.Published
	refused := func(why, want string, shown int64) {
		t.Helper()
		rec := httptest.NewRecorder()
		p.applyShown(rec, shown)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), want) || p.has("b") {
			t.Errorf("%s: %d %s", why, rec.Code, rec.Body)
		}
	}
	p.publish(bundle("2019-01-06"))
	refused("not saying which was shown", "changed_since", 0)
	s := p.check()
	announceDefinitions(p.d, s)
	refused("others were found since", "changed_since", shown)
	if p.unread() != 1 {
		t.Error("their notice was marked read")
	}
	p.apply(http.StatusOK)
	if p.unread() != 0 {
		t.Error("the notice is still unread")
	}

	// A check that began before an update can end after it, with older ones.
	older := bundle("2019-01-05")
	p.d.found.set([]byte("older"), &older, "")
	if s := buildStatus(p.d); s.Definitions != nil {
		t.Errorf("older ones than those in use are offered: %+v", s.Definitions)
	}
	rec := httptest.NewRecorder()
	if p.applyShown(rec, older.Published.Unix()); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "check_first") {
		t.Errorf("older ones than those in use: %d %s", rec.Code, rec.Body)
	}
}

// One notice for each file, also for two that say the same.
func TestDefinitionsNoticePerFile(t *testing.T) {
	p := newPublished(t)
	raise := func(published time.Time, c defs.Changes) {
		t.Helper()
		announceDefinitions(p.d, updateStatus{Definitions: &definitionsStatus{
			Available: true, Published: published.Unix(), Changes: c}})
	}
	noon := time.Date(2019, 1, 5, 12, 0, 0, 0, time.UTC)
	if err := p.d.DB.AddAlert(store.Alert{At: noon.Unix(), RuleID: definitionsRuleID, RuleName: "x",
		Title: "Tracker definitions of 2019-01-05 are available", Body: "Changes: pathways."}); err != nil {
		t.Fatal(err)
	}
	if err := p.d.DB.MarkAlertsRead(nil, noon); err != nil {
		t.Fatal(err)
	}
	pathways := defs.Changes{Pathways: true}
	raise(noon.Add(-time.Hour), pathways)
	if p.unread() != 0 {
		t.Error("a second notice for the file")
	}
	raise(noon.Add(time.Hour), pathways)
	if p.unread() != 1 {
		t.Error("no notice for a second file that day")
	}
	if err := p.d.DB.MarkAlertsRead(nil, noon); err != nil {
		t.Fatal(err)
	}
	raise(noon.Add(2*time.Hour), defs.Changes{OptOuts: []string{"X"}})
	if p.unread() != 1 {
		t.Error("no notice for one with other changes")
	}
}

// If the new ones can't be used after all, the next start doesn't try either.
func TestDefinitionsThatCannotBeUsedAreNotKept(t *testing.T) {
	p := newPublished(t)
	b := bundle("2019-01-05")
	if err := os.RemoveAll(filepath.Join(p.dir, "types")); err != nil {
		t.Fatal(err)
	}
	if err := useDefsFile(p.d, []byte("new"), &b); err == nil {
		t.Fatal("used without a types folder")
	}
	if _, err := os.Stat(p.d.DefsFile); err == nil {
		t.Error("the file was kept")
	}
	if err := os.WriteFile(p.d.DefsFile, []byte("before"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := useDefsFile(p.d, []byte("new"), &b); err == nil {
		t.Fatal("used without a types folder")
	}
	if got, _ := os.ReadFile(p.d.DefsFile); string(got) != "before" {
		t.Errorf("the file from before is now %q", got)
	}
}

// What must not be used: files that aren't ours, and older ones.
func TestDefinitionsRefused(t *testing.T) {
	p := newPublished(t)
	name := "/" + defbundle.FileName
	nothing := func(why, wantErr string) {
		t.Helper()
		s := p.check()
		errMsg := ""
		if s.Definitions != nil {
			errMsg = s.Definitions.Error
			if s.Definitions.Available {
				t.Errorf("%s: offered", why)
			}
		}
		if wantErr == "" && errMsg != "" || !strings.Contains(errMsg, wantErr) {
			t.Errorf("%s: error %q, want %q", why, errMsg, wantErr)
		}
		p.apply(http.StatusConflict)
	}
	nothing("nothing published yet", "")

	ours := p.key
	_, p.key, _ = ed25519.GenerateKey(nil)
	p.publish(bundle("2019-01-05"))
	nothing("someone else's key", "isn't signed")
	p.key = ours
	p.files[name] = "<html>"
	nothing("something else entirely", "isn't a definitions file")

	old := bundle("2019-01-05")
	old.App = "Beta-20000101"
	p.publish(old)
	nothing("from before this Yata", "")

	p.publish(bundle("2019-01-05"))
	p.check()
	p.apply(http.StatusOK)
	back := bundle("2019-01-04")
	delete(back.Files, "trackers/b.json")
	p.publish(back)
	nothing("older than the one in use", "")
	if !p.has("b") {
		t.Error("went back to older definitions")
	}

	keys := definitionKeys
	definitionKeys = nil
	p.publish(bundle("2019-01-06"))
	nothing("with no key in this Yata", "")
	definitionKeys = keys
}

// A kept file that can't be used leaves the definitions Yata came with.
func TestStartWithAnUnusableDefinitionsFile(t *testing.T) {
	p := newPublished(t)
	p.publish(bundle("2019-01-05"))
	good := p.files["/"+defbundle.FileName]
	old := bundle("2019-01-05")
	old.App = "Beta-20000101"
	p.publish(old)
	for why, body := range map[string]string{
		"cut short":             good[:len(good)/2],
		"changed":               strings.Replace(good, `"contents":"H4sI`, `"contents":"H4sJ`, 1),
		"from before this Yata": p.files["/"+defbundle.FileName],
	} {
		if body == good {
			t.Fatalf("%s: the file wasn't changed", why)
		}
		if err := os.WriteFile(p.d.DefsFile, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		p.start()
		if p.has("b") || !p.has("a") {
			t.Errorf("%s: it was used", why)
		}
	}
	if err := os.WriteFile(p.d.DefsFile, []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	if p.start(); !p.has("b") {
		t.Error("the file itself isn't used either, so this shows nothing")
	}
}

// If the file can't be kept, nothing changes: the next start would lose it.
func TestDefinitionsThatCannotBeKeptAreNotUsed(t *testing.T) {
	p := newPublished(t)
	p.publish(bundle("2019-01-05"))
	p.check()
	p.d.DefsFile = filepath.Join(t.TempDir(), "missing", defbundle.FileName)
	p.apply(http.StatusInternalServerError)
	if p.has("b") {
		t.Error("in use until the next start only")
	}
}
