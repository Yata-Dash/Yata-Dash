package config

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

// onSync replaces syncFile for one test.
func onSync(t *testing.T, f func(*os.File) error) {
	t.Helper()
	old := syncFile
	syncFile = f
	t.Cleanup(func() { syncFile = old })
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func tempCopies(t *testing.T, dir string) []string {
	t.Helper()
	left, err := filepath.Glob(filepath.Join(dir, ".config-*.json"))
	if err != nil {
		t.Fatal(err)
	}
	return left
}

// TestSaveIsOnDiskBeforeItReturns: a power cut after a save must not bring
// the old config back, so the new file is synced before it replaces the old
// one, and then the folder that records the replacement.
func TestSaveIsOnDiskBeforeItReturns(t *testing.T) {
	m := openTemp(t)
	var synced []string
	onSync(t, func(f *os.File) error {
		synced = append(synced, f.Name())
		// The old config until the new file is synced, the new one after.
		saved := strings.Contains(read(t, m.path), "https://t1.example.com")
		if f.Name() == filepath.Dir(m.path) {
			if !saved {
				t.Error("the folder was synced before the new file replaced the old one")
			}
		} else {
			if saved {
				t.Error("the new file replaced the old one before it was synced")
			}
			if !strings.Contains(read(t, f.Name()), "https://t1.example.com") {
				t.Error("the new file was synced before it was written")
			}
		}
		return f.Sync()
	})
	if err := m.AddTracker(models.Tracker{ID: "t1", Name: "t1", URL: "https://t1.example.com"}); err != nil {
		t.Fatal(err)
	}
	want := 2
	if runtime.GOOS == "windows" {
		want = 1 // the rename itself waits for the disk
	}
	if len(synced) != want {
		t.Errorf("synced %q, want %d syncs", synced, want)
	}
}

// TestSaveThatCantBeSyncedChangesNothing: the old config stays, in memory and
// on disk, and no copy of the new one, with every key in it, is left behind.
func TestSaveThatCantBeSyncedChangesNothing(t *testing.T) {
	m := openTemp(t)
	before := read(t, m.path)
	full := errors.New("disk full")
	onSync(t, func(*os.File) error { return full })
	if err := m.AddTracker(models.Tracker{ID: "t1", Name: "t1", URL: "https://t1.example.com"}); !errors.Is(err, full) {
		t.Fatalf("AddTracker = %v, want the sync's error", err)
	}
	if _, ok := m.Tracker("t1"); ok || read(t, m.path) != before {
		t.Error("the failed save changed something")
	}
	if left := tempCopies(t, filepath.Dir(m.path)); len(left) > 0 {
		t.Errorf("left behind: %q", left)
	}
}

// TestFailedReplaceLeavesNoCopy: nor is one left when the new file can't
// replace the old one (a virus scanner holding it open on Windows).
func TestFailedReplaceLeavesNoCopy(t *testing.T) {
	m := openTemp(t)
	m.path = filepath.Join(t.TempDir(), "config.json")
	if err := os.MkdirAll(filepath.Join(m.path, "in the way"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := m.AddTracker(models.Tracker{ID: "t1", Name: "t1", URL: "https://t1.example.com"}); err == nil {
		t.Fatal("AddTracker succeeded although config.json could not be replaced")
	}
	if left := tempCopies(t, filepath.Dir(m.path)); len(left) > 0 {
		t.Errorf("left behind: %q", left)
	}
}
