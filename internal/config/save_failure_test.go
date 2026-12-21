package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

// blockSaves points m at a path whose folder is a file, so every save fails.
func blockSaves(t *testing.T, m *Manager) {
	t.Helper()
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	m.path = filepath.Join(blocker, "config.json")
}

// Every write whose save fails leaves the config exactly as it was: a 500
// must not be followed by requests using a tracker, setting or digest state
// that never reached the disk.
func TestFailedSaveChangesNothing(t *testing.T) {
	seed := func(t *testing.T) *Manager {
		m := openTemp(t)
		for _, id := range []string{"t1", "t2", "t3"} {
			if err := m.AddTracker(models.Tracker{ID: id, Name: id, URL: "https://" + id + ".example.com"}); err != nil {
				t.Fatal(err)
			}
		}
		if err := m.UpdateDigestState(1000, []string{"t1"}); err != nil {
			t.Fatal(err)
		}
		return m
	}
	cases := []struct {
		name  string
		write func(m *Manager) error
	}{
		{"AddTracker", func(m *Manager) error {
			return m.AddTracker(models.Tracker{ID: "t4", Name: "t4", URL: "https://t4.example.com"})
		}},
		{"UpdateTracker", func(m *Manager) error {
			return m.UpdateTracker("t2", func(tr *models.Tracker) { tr.Name = "changed" })
		}},
		// The first of three, so a delete done in place would shift the
		// others even after the slice was restored.
		{"DeleteTracker", func(m *Manager) error { return m.DeleteTracker("t1") }},
		{"UpdateDigestState", func(m *Manager) error { return m.UpdateDigestState(2000, []string{"t2", "t3"}) }},
		{"UpdateSettings", func(m *Manager) error {
			s := m.Settings()
			s.ScrapeIntervalMinutes = 600
			return m.UpdateSettings(s)
		}},
		{"Reset", func(m *Manager) error { return m.Reset() }},
		{"Import", func(m *Manager) error {
			err := m.Import([]byte(`{"settings":{},"trackers":[{"id":"x1","name":"x1","url":"https://x1.example.com"}]}`), nil)
			if err != nil && strings.HasPrefix(err.Error(), "backup before import") {
				t.Fatalf("the backup failed, so the save was never reached: %v", err)
			}
			return err
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := seed(t)
			before := m.Snapshot()
			blockSaves(t, m)
			if err := c.write(m); err == nil {
				t.Fatal("the failed save was not reported")
			}
			if after := m.Snapshot(); !reflect.DeepEqual(before, after) {
				t.Errorf("a failed save changed the config\nbefore: %+v\nafter:  %+v", before, after)
			}
		})
	}
}

func TestUnknownTrackerIsNotFound(t *testing.T) {
	m := openTemp(t)
	if err := m.UpdateTracker("nope", func(*models.Tracker) {}); !errors.Is(err, ErrTrackerNotFound) {
		t.Errorf("UpdateTracker: err = %v, want ErrTrackerNotFound", err)
	}
	if err := m.DeleteTracker("nope"); !errors.Is(err, ErrTrackerNotFound) {
		t.Errorf("DeleteTracker: err = %v, want ErrTrackerNotFound", err)
	}
}

// RemoveTracker hands back the tracker as it was stored when it was removed,
// an edit saved after the caller's own read included, so putting it back
// can't undo that edit.
func TestRemoveTrackerReturnsTheStoredTracker(t *testing.T) {
	m := openTemp(t)
	if err := m.AddTracker(models.Tracker{ID: "t1", Name: "alpha", URL: "https://alpha.example.com", APIKey: "old"}); err != nil {
		t.Fatal(err)
	}
	read, _ := m.Tracker("t1")
	if err := m.UpdateTracker("t1", func(tr *models.Tracker) { tr.APIKey = "new" }); err != nil {
		t.Fatal(err)
	}
	got, err := m.RemoveTracker("t1")
	if err != nil {
		t.Fatal(err)
	}
	if got.APIKey != "new" || read.APIKey != "old" {
		t.Errorf("removed tracker has key %q, want the edited %q", got.APIKey, "new")
	}
	if _, ok := m.Tracker("t1"); ok {
		t.Error("the tracker is still there")
	}
}
