package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Yata-Dash/Yata-Dash/internal/version"
)

const changelog = `# Changelog

## [Unreleased]

- Not out yet

## [Beta-20990103a]

### Fixed

- Third

## [Beta-20990102]

- Second,
  on two lines

## [Beta-20990101]

- First

<!-- end -->
`

func TestReleasesBetween(t *testing.T) {
	for name, text := range map[string]string{"LF": changelog, "CRLF": strings.ReplaceAll(changelog, "\n", "\r\n")} {
		got := releasesBetween(text, "Beta-20990101", "Beta-20990103a")
		want := []releaseNotes{
			{"Beta-20990103a", "### Fixed\n\n- Third"},
			{"Beta-20990102", "- Second,\n  on two lines"},
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", name, got, want)
		}
	}
	// main's changelog can be ahead of its versions.json.
	if got := releasesBetween(changelog, "Beta-20990101", "Beta-20990102"); len(got) != 1 || got[0].Version != "Beta-20990102" {
		t.Errorf("up to Beta-20990102: got %q", got)
	}
}

// repo stands in for the files on GitHub, and forgets what a check found when
// the test ends.
func repo(t *testing.T, files map[string]string) (url string, asked *[]string) {
	t.Helper()
	asked = new([]string)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*asked = append(*asked, r.URL.Path)
		body, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, body)
	}))
	client := updateClient
	updateClient = srv.Client()
	t.Cleanup(func() {
		srv.Close()
		updateClient, updRemote, updErr, updReleases = client, nil, "", nil
	})
	return srv.URL, asked
}

func check(t *testing.T, d *Deps, url string) updateStatus {
	t.Helper()
	if err := fetchRemoteManifest(d, url+"/versions.json"); err != nil {
		t.Fatal(err)
	}
	fetchReleaseNotes(d, url+"/CHANGELOG.md")
	return buildStatus(d)
}

func TestCheckReadsWhatIsNew(t *testing.T) {
	d := testDeps(t)
	files := map[string]string{"/versions.json": `{"app":"Beta-20990102"}`, "/CHANGELOG.md": changelog}
	url, asked := repo(t, files)

	s := check(t, d, url)
	if len(s.Releases) != 2 || s.Releases[0].Version != "Beta-20990102" || s.Releases[1].Notes != "- First\n\n<!-- end -->" {
		t.Fatalf("releases = %q", s.Releases)
	}
	check(t, d, url)
	if n := strings.Count(strings.Join(*asked, " "), "CHANGELOG"); n != 1 {
		t.Errorf("the changelog was read %d times for one new version", n)
	}
	files["/versions.json"] = `{"app":"Beta-20990103a"}`
	if s := check(t, d, url); len(s.Releases) != 3 {
		t.Errorf("after a newer release: %q", s.Releases)
	}
}

func TestCheckWithNothingNewReadsNoNotes(t *testing.T) {
	d := testDeps(t)
	url, asked := repo(t, map[string]string{"/versions.json": `{"app":"` + version.Version + `"}`, "/CHANGELOG.md": changelog})
	if s := check(t, d, url); s.App.Available || len(s.Releases) > 0 {
		t.Errorf("status = %+v", s)
	}
	if slices.Contains(*asked, "/CHANGELOG.md") {
		t.Error("the changelog was read with no newer version")
	}
}

// Notes that can't be read leave the check's result standing.
func TestCheckWithoutNotes(t *testing.T) {
	d := testDeps(t)
	url, _ := repo(t, map[string]string{"/versions.json": `{"app":"Beta-20990102"}`})
	if s := check(t, d, url); !s.App.Available || s.Error != "" || len(s.Releases) > 0 {
		t.Errorf("status = %+v", s)
	}
}

func TestInstallKind(t *testing.T) {
	t.Setenv("YATA_INSTALL", "")
	const latest = "Beta-20990102"
	unzipped, checkout := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(checkout, "go.mod"), []byte("module x"), 0o600); err != nil {
		t.Fatal(err)
	}

	in := installOf(unzipped, latest)
	if in.Kind != "release" || in.OS != runtime.GOOS {
		t.Errorf("unzipped release: %+v", in)
	}
	platform := runtime.GOOS + "/" + runtime.GOARCH
	want := ""
	if slices.Contains(releasePlatforms, platform) {
		want = releasesURL + "/download/" + latest + "/yata-" + latest + "-" + runtime.GOOS + "-" + runtime.GOARCH + ".zip"
	}
	if in.Download != want {
		t.Errorf("download = %q, want %q", in.Download, want)
	}
	// It becomes part of an address, so nothing but a release's name will do.
	if in := installOf(unzipped, "../../x"); in.Download != "" {
		t.Errorf("download for a strange version = %q", in.Download)
	}
	if in := installOf(checkout, latest); in.Kind != "source" || in.Download != "" {
		t.Errorf("checkout: %+v", in)
	}
	t.Setenv("YATA_INSTALL", "docker")
	if in := installOf(unzipped, latest); in.Kind != "docker" || in.Download != "" {
		t.Errorf("Docker image: %+v", in)
	}
}

// The zips and the image are made elsewhere, and what this says about them has
// to match.
func TestInstallMatchesWhatIsShipped(t *testing.T) {
	script, err := os.ReadFile("../../scripts/package.sh")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^TARGETS=\((.*?)\)`).FindSubmatch(script)
	if m == nil || !slices.Equal(strings.Fields(string(m[1])), releasePlatforms) {
		t.Errorf("scripts/package.sh builds %s, releasePlatforms has %v", m, releasePlatforms)
	}
	if !strings.Contains(string(script), `name="yata-${VERSION}-${os}-${arch}"`) {
		t.Error("scripts/package.sh names the zips differently from installOf")
	}
	if assets := regexp.MustCompile(`(?m)^ASSETS=.*go\.mod`).Find(script); assets != nil {
		t.Error("the zips hold go.mod, which installOf takes for a source checkout")
	}
	docker, err := os.ReadFile("../../Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(docker), "YATA_INSTALL=docker") {
		t.Error("the Docker image doesn't say it is one")
	}
}
