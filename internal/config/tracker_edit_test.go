package config

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

// An edit that is refused, or whose save fails, leaves the stored tracker as
// it was, maps included.
func TestEditTrackerKeepsNothingOnFailure(t *testing.T) {
	m := openTemp(t)
	if err := m.AddTracker(models.Tracker{
		ID: "t1", Name: "alpha", URL: "https://alpha.example.com", APIKey: "k1",
		Targets: map[string]string{"ratio": "1"}, ManualStats: map[string]string{"seed_size": "1 TiB"},
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := m.EditTracker("t1", func(tr *models.Tracker) error {
		tr.APIKey = "changed"
		tr.Targets["ratio"] = "9"
		tr.ManualStats["seed_size"] = "9 TiB"
		return errors.New("refused")
	}); err == nil {
		t.Fatal("mutate error was not returned")
	}
	got, _ := m.Tracker("t1")
	if got.APIKey != "k1" || got.Targets["ratio"] != "1" || got.ManualStats["seed_size"] != "1 TiB" {
		t.Errorf("a refused edit reached the stored tracker: %+v", got)
	}

	// A file where the config's folder should be makes the save fail.
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	m.path = filepath.Join(blocker, "config.json")
	if _, err := m.EditTracker("t1", func(tr *models.Tracker) error {
		tr.URL = "https://beta.example.org"
		return nil
	}); err == nil {
		t.Fatal("save error was not returned")
	}
	if got, _ := m.Tracker("t1"); got.URL != "https://alpha.example.com" {
		t.Errorf("after a failed save the URL is %q", got.URL)
	}

	if _, err := m.EditTracker("nope", func(*models.Tracker) error { return nil }); !errors.Is(err, ErrTrackerNotFound) {
		t.Errorf("unknown id: err = %v, want ErrTrackerNotFound", err)
	}
}
