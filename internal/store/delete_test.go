package store

import (
	"path/filepath"
	"testing"
	"time"
)

// A tracker's stored data is deleted all together or not at all: a failure
// part-way must not leave some tables cleaned and others not.
func TestDeleteTrackerIsAllOrNothing(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "yata.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	if err := db.ReplaceLayer("t1", "api", map[string]any{"uploaded": 400.0}, at); err != nil {
		t.Fatal(err)
	}
	if err := db.RecordScrape("t1", at, true, ""); err != nil {
		t.Fatal(err)
	}
	// stat_layers is deleted first, scrape_log later: make the later one fail.
	if _, err := db.sql.Exec(`CREATE TRIGGER keep_scrape_log BEFORE DELETE ON scrape_log
		BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteTracker("t1"); err == nil {
		t.Fatal("DeleteTracker succeeded although the scrape log could not be deleted")
	}
	if layer, err := db.Layer("t1", "api"); err != nil || len(layer) == 0 {
		t.Errorf("a failed delete removed the stat layer: %v, %v", layer, err)
	}

	if _, err := db.sql.Exec(`DROP TRIGGER keep_scrape_log`); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteTracker("t1"); err != nil {
		t.Fatal(err)
	}
	if layer, _ := db.Layer("t1", "api"); len(layer) != 0 {
		t.Errorf("stat layer left after a delete: %v", layer)
	}
	if last, _ := db.LastScrape("t1"); last != 0 {
		t.Errorf("scrape log left after a delete: last=%d", last)
	}
}
