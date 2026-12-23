package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/defbundle"
	"github.com/Yata-Dash/Yata-Dash/internal/version"
)

// repo is a made-up repository with a definitions folder.
type repo struct {
	t   *testing.T
	dir string
}

func newRepo(t *testing.T) repo {
	t.Helper()
	// None of this machine's git settings: hooks, signing, line endings.
	empty := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", empty)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, who := range []string{"AUTHOR", "COMMITTER"} {
		t.Setenv("GIT_"+who+"_NAME", "alice")
		t.Setenv("GIT_"+who+"_EMAIL", "alice@example.com")
	}
	r := repo{t, t.TempDir()}
	r.git("init", "-q", "-b", "dev")
	r.commit(map[string]string{
		"defs/types/soft.json":           `{"schema_version":1,"key":"soft","label":"Soft","api":{"kind":"none"}}`,
		"defs/optout.json":               `[]`,
		"defs/pathways/routes.json":      `{"schema_version":1}`,
		"defs/templates/a.template.json": `not published`,
		"README.md":                      "neither is this",
	})
	return r
}

func (r repo) git(args ...string) string {
	r.t.Helper()
	out, err := git(r.dir, args...)
	if err != nil {
		r.t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

// commit writes files ("" deletes one) and returns the commit.
func (r repo) commit(files map[string]string) string {
	r.t.Helper()
	for p, body := range files {
		full := filepath.Join(r.dir, filepath.FromSlash(p))
		if body == "" {
			if err := os.Remove(full); err != nil {
				r.t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			r.t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			r.t.Fatal(err)
		}
	}
	r.git("add", "-A")
	r.git("commit", "-q", "-m", "change")
	return r.git("rev-parse", "HEAD")
}

func tracker(key, more string) string {
	return fmt.Sprintf(`{"schema_version":1,"key":%q,"name":%q,"url":"https://%s.example","type":"soft"%s}`, key, key, key, more)
}

func ids(bodies ...string) []string {
	var out []string
	for _, b := range bodies {
		out = append(out, defbundle.ID([]byte(b)))
	}
	slices.Sort(out)
	return out
}

func TestBuildReadsTheCommitAndItsHistory(t *testing.T) {
	r := newRepo(t)
	a1, a2, a3 := tracker("a", `,"abbr":"1"`), tracker("a", `,"abbr":"2"`), tracker("a", `,"abbr":"3"`)
	brief := tracker("a", `,"abbr":"brief"`)
	gone := tracker("gone", "")
	r.commit(map[string]string{"defs/trackers/a.json": a1, "defs/trackers/gone.json": gone})
	// A version that only ever was on a branch merged since.
	r.git("switch", "-q", "-c", "side")
	r.commit(map[string]string{"defs/trackers/a.json": brief})
	r.commit(map[string]string{"defs/trackers/a.json": a2})
	r.git("switch", "-q", "dev")
	r.commit(map[string]string{"README.md": "changed"})
	r.git("merge", "-q", "--no-ff", "-m", "merge", "side")
	r.commit(map[string]string{"defs/trackers/gone.json": ""})
	head := r.commit(map[string]string{"defs/trackers/a.json": a3})
	// Neither the working tree nor a branch that isn't part of the commit counts.
	r.git("switch", "-q", "-c", "elsewhere")
	r.commit(map[string]string{"defs/trackers/a.json": tracker("a", `,"abbr":"4"`)})
	r.git("switch", "-q", "dev")
	if err := os.WriteFile(filepath.Join(r.dir, "defs", "trackers", "a.json"), []byte("half written"), 0o644); err != nil {
		t.Fatal(err)
	}

	b, err := build(r.dir)
	if err != nil {
		t.Fatal(err)
	}
	if b.Commit != head || b.App != version.Version {
		t.Errorf("built from %s, %s", b.Commit, b.App)
	}
	var paths []string
	for _, p := range []string{"types/soft.json", "optout.json", "pathways/routes.json", "trackers/a.json"} {
		if _, ok := b.Files[p]; ok {
			paths = append(paths, p)
		}
	}
	if len(paths) != 4 || len(b.Files) != 4 {
		t.Errorf("files %v", b.Files)
	}
	if b.Files["trackers/a.json"] != a3 {
		t.Errorf("a.json is %s", b.Files["trackers/a.json"])
	}
	if want := map[string][]string{"trackers/a.json": ids(a1, a2, brief), "trackers/gone.json": ids(gone)}; !reflect.DeepEqual(b.Older, want) {
		t.Errorf("older %v, want %v", b.Older, want)
	}

	shallow := repo{t, filepath.Join(t.TempDir(), "shallow")}
	r.git("clone", "-q", "--depth", "1", "file://"+filepath.ToSlash(r.dir), shallow.dir)
	if _, err := build(shallow.dir); err == nil {
		t.Error("built from a clone without history: every installed file would look like the user's own")
	}
}

func TestRun(t *testing.T) {
	r := newRepo(t)
	first := r.commit(map[string]string{"defs/trackers/a.json": tracker("a", "")})
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "key")
	pub, err := makeKey(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := makeKey(keyFile); err == nil {
		t.Error("a second key was written over the first")
	}
	key, _ := os.ReadFile(keyFile)
	raw, _ := base64.StdEncoding.DecodeString(pub)
	trusted := []ed25519.PublicKey{raw}
	now := time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)
	out := func(name string) string { return filepath.Join(dir, name) }
	publish := func(name, previous string) (string, error) {
		return run(r.dir, out(name), previous, string(key), trusted, now)
	}
	written := func(name string) bool { _, err := os.Stat(out(name)); return err == nil }

	if _, err := publish("1", out("nothing published yet")); err != nil {
		t.Fatal(err)
	}
	file, _ := os.ReadFile(out("1"))
	b, err := defbundle.Open(file, trusted)
	if err != nil {
		t.Fatal(err)
	}
	if b.Commit != first || !b.Published.Equal(now) {
		t.Errorf("published %s at %s", b.Commit, b.Published)
	}

	r.commit(map[string]string{"README.md": "no definition changed"})
	if said, err := publish("same", out("1")); err != nil || written("same") || !strings.Contains(said, "nothing new") {
		t.Errorf("with nothing new: %q, %v, written %v", said, err, written("same"))
	}
	r.commit(map[string]string{"defs/trackers/b.json": tracker("b", "")})
	if _, err := publish("2", out("1")); err != nil || !written("2") {
		t.Errorf("a new tracker: %v", err)
	}

	refused := func(name, why string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), why) || written(name) {
			t.Errorf("%s: %v (written: %v), want a refusal with %q", name, err, written(name), why)
		}
	}
	// As here: dev is merged into main for a release, and work goes on in dev.
	r.git("switch", "-q", "-c", "main", first)
	r.commit(map[string]string{"MAIN.md": "main's own"})
	r.git("merge", "-q", "--no-ff", "-m", "release", "dev")
	if _, err := publish("release", out("2")); err != nil {
		t.Errorf("main after a release: %v", err)
	}
	r.git("switch", "-q", "dev")
	r.commit(map[string]string{"defs/trackers/b.json": tracker("b", `,"abbr":"B"`)})
	if _, err := publish("between", out("release")); err != nil || !written("between") {
		t.Errorf("dev between releases: %v", err)
	}
	r.git("switch", "-q", "main")
	_, err = publish("back", out("between"))
	refused("back", "older trackers/b.json", err)

	r.git("switch", "-q", "-c", "behind", first)
	r.commit(map[string]string{"defs/trackers/c.json": tracker("c", "")})
	_, err = publish("behind", out("2"))
	refused("behind", "isn't part of", err)
	r.git("switch", "-q", "dev")

	r.commit(map[string]string{"defs/trackers/c.json": tracker("c", `,"misspelt":1`)})
	_, err = publish("faulty", out("2"))
	refused("faulty", "misspelt", err)
	r.commit(map[string]string{"defs/trackers/c.json": tracker("c", "")})

	other := filepath.Join(dir, "otherkey")
	if _, err := makeKey(other); err != nil {
		t.Fatal(err)
	}
	otherKey, _ := os.ReadFile(other)
	_, err = run(r.dir, out("wrongkey"), out("2"), string(otherKey), trusted, now)
	refused("wrongkey", "would refuse", err)

	// To replace a key: both sign, then the old one goes.
	newPub, newKey, _ := ed25519.GenerateKey(nil)
	both := string(key) + "\n" + base64.StdEncoding.EncodeToString(newKey.Seed())
	bothTrusted := append(trusted, newPub)
	if _, err := publish("3", out("2")); err != nil {
		t.Fatal(err)
	}
	if _, err := run(r.dir, out("bothkeys"), out("3"), both, bothTrusted, now); err != nil || !written("bothkeys") {
		t.Fatalf("a second key, nothing else new: %v", err)
	}
	file, _ = os.ReadFile(out("bothkeys"))
	for _, k := range bothTrusted {
		if _, err := defbundle.Open(file, []ed25519.PublicKey{k}); err != nil {
			t.Errorf("with both keys: %v", err)
		}
	}
	for _, keys := range []string{both, base64.StdEncoding.EncodeToString(newKey.Seed())} {
		if said, err := run(r.dir, out("again"), out("bothkeys"), keys, bothTrusted, now); err != nil || written("again") || !strings.Contains(said, "nothing new") {
			t.Errorf("again: %q, %v", said, err)
		}
	}

	r.commit(map[string]string{"defs/pathways/routes.json": `{"schema_version":1,"routes":{}}`})
	_, err = publish("pathways", out("3"))
	refused("pathways", "routes.json", err)
	r.git("reset", "-q", "--hard", "HEAD~1")
	_, err = run(r.dir, out("nokey"), out("2"), " ", trusted, now)
	refused("nokey", "is empty", err)
	_, err = run(r.dir, out("badkey"), out("2"), "hunter2", trusted, now)
	refused("badkey", "doesn't hold a key", err)
	if strings.Contains(err.Error(), "hunter2") {
		t.Error("the key was printed")
	}
	if err := os.WriteFile(out("2"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = publish("unknown", out("2"))
	refused("unknown", "can't be opened", err)
}
