package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Yata-Dash/Yata-Dash/internal/version"
)

// Run again by a test with this set, the test binary is Yata itself.
func TestMain(m *testing.M) {
	if os.Getenv("YATA_TEST_RUN_MAIN") != "" {
		main()
		return
	}
	os.Exit(m.Run())
}

// A start that fails once the config is converted is tried again, by Docker on
// its own. The copy from before the update stays the one from before.
func TestFailedStartsKeepTheSafetyCopy(t *testing.T) {
	const before = `{"settings":{"qui_url":"http://192.0.2.1:7476","qui_api_key":"made-up"}}`
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(configPath, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	for start := 1; start <= 2; start++ {
		cmd := exec.Command(os.Args[0], "--config", configPath, "--data", filepath.Join(dir, "yata.db"), "--defs", filepath.Join(dir, "missing"))
		cmd.Env = append(os.Environ(), "YATA_TEST_RUN_MAIN=1")
		if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "defs: ") {
			t.Fatalf("start %d didn't fail on the definitions: %v\n%s", start, err, out)
		}
		if now, err := os.ReadFile(configPath); err != nil || string(now) == before {
			t.Fatalf("start %d converted nothing, so this tests nothing: %v", start, err)
		}
		copied, err := os.ReadFile(filepath.Join(dir, "backups", "before-"+version.Version, "config.json"))
		if err != nil || string(copied) != before {
			t.Errorf("after start %d the copy holds %s, %v", start, copied, err)
		}
	}
}

// --allowed-hosts / YATA_ALLOWED_HOSTS is the deployment-level half of the
// host allow-list; the other half lives in Settings → Network and is read
// live by the server (see internal/api/hostguard.go, allowedHostsFor).
func TestSplitHosts(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want []string
	}{
		{"unset", "", nil},
		{"whitespace only", "   ", nil},
		{"one", "yata.example.com", []string{"yata.example.com"}},
		{"several with spacing", "a.example, b.example ,c.example",
			[]string{"a.example", "b.example", "c.example"}},
		{"trailing comma does not create a blank host", "a.example,", []string{"a.example"}},
		{"interior blanks dropped", "a.example,,b.example", []string{"a.example", "b.example"}},
		{"wildcard passes through — only settable here, not from the UI", "*", []string{"*"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := splitHosts(c.in); !reflect.DeepEqual(got, c.want) {
				t.Errorf("splitHosts(%q) = %v, want %v", c.in, got, c.want)
			}
		})
	}
}
