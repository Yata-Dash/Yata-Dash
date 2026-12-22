package safetycopy

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/store"
)

const oldConfig = `{"settings":{"qui_url":"http://192.0.2.1"}}`

// install is a data folder as a version of Yata leaves it: "" is one from
// before the version was recorded.
func install(t *testing.T, version string) (configPath, dataPath string) {
	t.Helper()
	dir := t.TempDir()
	configPath, dataPath = filepath.Join(dir, "config.json"), filepath.Join(dir, "yata.db")
	if err := os.WriteFile(configPath, []byte(oldConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, dataPath, version, "1.00 TiB")
	return configPath, dataPath
}

// run is one version of Yata running on the database and storing a stat.
func run(t *testing.T, dataPath, version, uploaded string) {
	t.Helper()
	db, err := store.Open(dataPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if version != "" {
		if err := db.SetVersion(version); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.ReplaceLayer("one", "api", map[string]any{"uploaded": uploaded}, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func uploadedIn(t *testing.T, dataPath string) any {
	t.Helper()
	db, err := store.Open(dataPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	layers, err := db.Layers("one")
	if err != nil {
		t.Fatal(err)
	}
	return layers["api"]["uploaded"].Value
}

func take(t *testing.T, configPath, dataPath, version string) string {
	t.Helper()
	folder, err := Take(configPath, dataPath, version)
	if err != nil {
		t.Fatalf("Take(%s): %v", version, err)
	}
	return folder
}

func inBackups(t *testing.T, configPath string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(filepath.Dir(configPath), "backups"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// The first start of a newer version copies both files as they were, whether
// or not the version before it was recorded, and what the newer version writes
// afterwards is not in the copy.
func TestNewerVersionCopiesWhatWasThere(t *testing.T) {
	for _, before := range []string{"", "Beta-20260101"} {
		configPath, dataPath := install(t, before)

		folder := take(t, configPath, dataPath, "Beta-20260102")
		run(t, dataPath, "Beta-20260102", "2.00 TiB")

		if want := filepath.Join(filepath.Dir(configPath), "backups", "before-Beta-20260102"); folder != want {
			t.Fatalf("from %q: copied to %q, want %q", before, folder, want)
		}
		if raw, err := os.ReadFile(filepath.Join(folder, "config.json")); err != nil || string(raw) != oldConfig {
			t.Errorf("from %q: config copy = %q, %v", before, raw, err)
		}
		copied := filepath.Join(folder, "yata.db")
		if last, err := store.LastVersion(copied); err != nil || last != before {
			t.Errorf("from %q: the copy says %q ran on it, %v", before, last, err)
		}
		if got := uploadedIn(t, copied); got != "1.00 TiB" {
			t.Errorf("from %q: uploaded in the copy = %v, want the old value", before, got)
		}
		if got := uploadedIn(t, dataPath); got != "2.00 TiB" {
			t.Errorf("from %q: uploaded = %v, want the new value", before, got)
		}
	}
}

// Yata is stopped, not closed, so its last writes can still be in the
// write-ahead log.
func TestCopyHoldsTheWriteAheadLog(t *testing.T) {
	configPath, dataPath := install(t, "Beta-20260101")
	db, err := store.Open(dataPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.ReplaceLayer("one", "api", map[string]any{"uploaded": "1.50 TiB"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(dataPath + "-wal"); err != nil || info.Size() == 0 {
		t.Fatalf("nothing is waiting in the log, so this tests nothing: %v", err)
	}

	folder := take(t, configPath, dataPath, "Beta-20260102")
	if got := uploadedIn(t, filepath.Join(folder, "yata.db")); got != "1.50 TiB" {
		t.Errorf("uploaded in the copy = %v, want the value from the log", got)
	}
}

func TestNothingToCopy(t *testing.T) {
	dir := t.TempDir()
	if folder := take(t, filepath.Join(dir, "config.json"), filepath.Join(dir, "yata.db"), "Beta-20260102"); folder != "" {
		t.Errorf("a new install was copied to %s", folder)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("a new install was left with %v", left)
	}

	configPath, dataPath := install(t, "Beta-20260102")
	for _, version := range []string{"Beta-20260102", "Beta-20260101"} {
		if folder := take(t, configPath, dataPath, version); folder != "" {
			t.Errorf("starting %s on data Beta-20260102 ran on copied it to %s", version, folder)
		}
	}
}

// Only the copy from the latest update is kept, and the user's own files in
// the folder are left alone.
func TestLatestCopyReplacesEarlierOnes(t *testing.T) {
	configPath, dataPath := install(t, "Beta-20260101")
	take(t, configPath, dataPath, "Beta-20260102")
	run(t, dataPath, "Beta-20260102", "2.00 TiB")
	backups := filepath.Join(filepath.Dir(configPath), "backups")
	for _, dir := range []string{"before-cleanup", "before-Beta-20260102-mine", "before-Beta-20260102b.partial"} {
		if err := os.Mkdir(filepath.Join(backups, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(backups, "config-backup-20260101-000000.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	take(t, configPath, dataPath, "Beta-20260103a")
	want := []string{"before-Beta-20260102-mine", "before-Beta-20260103a", "before-cleanup", "config-backup-20260101-000000.json"}
	if got := inBackups(t, configPath); !slices.Equal(got, want) {
		t.Errorf("backups holds %v, want %v", got, want)
	}
}

// A copy that can't be made leaves the earlier one in place, and nothing half
// done.
func TestFailedCopyKeepsTheEarlierOne(t *testing.T) {
	configPath, dataPath := install(t, "Beta-20260101")
	take(t, configPath, dataPath, "Beta-20260102")
	run(t, dataPath, "Beta-20260102", "2.00 TiB")
	if err := os.Remove(configPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(configPath, 0o700); err != nil { // can't be read as a file
		t.Fatal(err)
	}

	if folder, err := Take(configPath, dataPath, "Beta-20260103"); err == nil {
		t.Fatalf("an unreadable config was copied to %q", folder)
	}
	if got := inBackups(t, configPath); !slices.Equal(got, []string{"before-Beta-20260102"}) {
		t.Errorf("backups holds %v, want only the earlier copy", got)
	}
}

// Going back is putting the two files back. The older version then runs on
// them, and updating again copies again.
func TestGoingBackAndUpdatingAgain(t *testing.T) {
	configPath, dataPath := install(t, "Beta-20260101")
	folder := take(t, configPath, dataPath, "Beta-20260102")
	run(t, dataPath, "Beta-20260102", "2.00 TiB")

	for _, side := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(dataPath + side); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(folder, "yata.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dataPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if folder := take(t, configPath, dataPath, "Beta-20260101"); folder != "" {
		t.Errorf("the older version copied its own data to %s", folder)
	}
	run(t, dataPath, "Beta-20260101", "1.25 TiB")

	again := take(t, configPath, dataPath, "Beta-20260102")
	if got := uploadedIn(t, filepath.Join(again, "yata.db")); got != "1.25 TiB" {
		t.Errorf("uploaded in the second copy = %v, want what the older version stored", got)
	}
}
