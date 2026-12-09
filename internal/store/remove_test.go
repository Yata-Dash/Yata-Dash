package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// trackers is a config in miniature for TrackerExists.
type trackers struct {
	mu  sync.Mutex
	ids map[string]bool
}

func (c *trackers) exists(id string) bool { c.mu.Lock(); defer c.mu.Unlock(); return c.ids[id] }
func (c *trackers) set(id string, on bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ids[id] = on
	return nil
}

func openWithTrackers(t *testing.T, ids ...string) (*DB, *trackers) {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "yata.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	c := &trackers{ids: map[string]bool{}}
	for _, id := range ids {
		c.ids[id] = true
	}
	db.TrackerExists = c.exists
	return db, c
}

// Every write of a removed tracker's data is refused, so nothing still running
// when it was removed can store anything for it.
func TestRemovedTrackerTakesNoWrites(t *testing.T) {
	db, c := openWithTrackers(t, "t1")
	at := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	if err := db.ReplaceLayer("t1", "api", map[string]any{"uploaded": 400.0}, at); err != nil {
		t.Fatal(err)
	}
	if err := db.RemoveTracker("t1", func() error { return c.set("t1", false) }, nil); err != nil {
		t.Fatal(err)
	}

	writes := map[string]error{
		"layer":      db.ReplaceLayer("t1", "api", map[string]any{"uploaded": 500.0}, at),
		"history":    db.AddHistory("t1", at, map[string]float64{"uploaded": 500}),
		"daily":      db.RecordDaily("t1", at, map[string]float64{"uploaded": 500}),
		"scrape log": db.RecordScrape("t1", at, true, ""),
		"event":      db.AddEvent("t1", at, "group_change", "User → Power User"),
		"connection": db.RecordConnection("t1", at, true, "", "api"),
		"check":      db.RecordCheck(Check{TrackerID: "t1", Channel: "api", At: at.Unix(), Status: "ok"}),
		"ladder":     db.SaveGroupLadder("t1", []byte(`[]`), at),
	}
	for what, err := range writes {
		if !errors.Is(err, ErrTrackerGone) {
			t.Errorf("%s write for a removed tracker: %v, want ErrTrackerGone", what, err)
		}
	}
	if layers, _ := db.Layers("t1"); len(layers) != 0 {
		t.Errorf("stat layers after the removal: %v", layers)
	}
	if last, err := db.LastScrape("t1"); err != nil || last != 0 {
		t.Errorf("scrape log after the removal: %d, %v", last, err)
	}
}

// Nor does a scrape attempt still waiting to be written when the tracker went,
// with its data not deleted yet: reading the log would otherwise write it.
func TestRemovedTrackersUnwrittenScrapesStayUnwritten(t *testing.T) {
	db, c := openWithTrackers(t, "t1")
	at := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	if _, err := db.sql.Exec(`CREATE TRIGGER fail_scrape_log BEFORE INSERT ON scrape_log
		BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	if err := db.RecordScrape("t1", at, true, ""); err == nil {
		t.Fatal("RecordScrape succeeded with writes blocked")
	}
	commit = func(tx *sql.Tx) error { _ = tx.Rollback(); return errors.New("commit: disk full") }
	t.Cleanup(func() { commit = (*sql.Tx).Commit })
	err := db.RemoveTracker("t1", func() error { return c.set("t1", false) },
		func() error { return errors.New("config: disk full") })
	if !errors.Is(err, ErrRemovalPending) {
		t.Fatalf("RemoveTracker = %v, want it pending", err)
	}
	commit = (*sql.Tx).Commit
	if _, err := db.sql.Exec(`DROP TRIGGER fail_scrape_log`); err != nil {
		t.Fatal(err)
	}

	if _, err := db.LastScrape("t1"); !errors.Is(err, ErrTrackerGone) {
		t.Errorf("LastScrape = %v, want ErrTrackerGone", err)
	}
	if _, err := db.ScrapesSince("t1", at.Add(-time.Hour)); !errors.Is(err, ErrTrackerGone) {
		t.Errorf("ScrapesSince = %v, want ErrTrackerGone", err)
	}
	var n int
	if err := db.sql.QueryRow(`SELECT COUNT(*) FROM scrape_log`).Scan(&n); err != nil || n != 0 {
		t.Errorf("scrape log rows for the removed tracker: %d, %v", n, err)
	}
	// Once the removal finishes there is nothing left to write.
	if err := db.FinishRemovals(); err != nil {
		t.Fatal(err)
	}
	if last, err := db.LastScrape("t1"); err != nil || last != 0 {
		t.Errorf("LastScrape after the removal finished: %d, %v", last, err)
	}
}

// A write that comes while a removal runs waits for it, and is then refused:
// it can't land between the data's deletion and the tracker's.
func TestWriteDuringRemovalWaitsAndIsRefused(t *testing.T) {
	db, c := openWithTrackers(t, "t1")
	at := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	wrote := make(chan error, 1)
	err := db.RemoveTracker("t1", func() error {
		go func() { wrote <- db.ReplaceLayer("t1", "api", map[string]any{"uploaded": 500.0}, at) }()
		select {
		case err := <-wrote:
			t.Errorf("a write landed during the removal: %v", err)
		case <-time.After(100 * time.Millisecond):
		}
		return c.set("t1", false)
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-wrote; !errors.Is(err, ErrTrackerGone) {
		t.Errorf("the waiting write: %v, want ErrTrackerGone", err)
	}
}

// A removal whose config change fails, or whose commit fails, leaves the
// tracker with all its history. Only if putting it back fails too is the
// tracker gone with its history still here: the error says the removal is
// pending, and FinishRemovals completes it. A kept tracker keeps its history
// through FinishRemovals.
func TestFailedRemovalKeepsTheTrackerAndItsHistory(t *testing.T) {
	at := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	cfgFull := errors.New("config: disk full")
	commitFull := errors.New("commit: disk full")
	for _, tc := range []struct {
		name         string
		removeFails  bool
		commitFails  bool
		restoreFails bool
		wantExists   bool
		wantErrIs    error
	}{
		{name: "config", removeFails: true, wantExists: true, wantErrIs: cfgFull},
		{name: "commit", commitFails: true, wantExists: true, wantErrIs: commitFull},
		{name: "commit and restore", commitFails: true, restoreFails: true, wantErrIs: ErrRemovalPending},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, c := openWithTrackers(t, "t1")
			if err := db.ReplaceLayer("t1", "api", map[string]any{"uploaded": 400.0}, at); err != nil {
				t.Fatal(err)
			}
			if tc.commitFails {
				commit = func(tx *sql.Tx) error { _ = tx.Rollback(); return commitFull }
				t.Cleanup(func() { commit = (*sql.Tx).Commit })
			}
			err := db.RemoveTracker("t1",
				func() error {
					if tc.removeFails {
						return cfgFull
					}
					return c.set("t1", false)
				},
				func() error {
					if tc.restoreFails {
						return errors.New("config: still full")
					}
					return c.set("t1", true)
				})
			if !errors.Is(err, tc.wantErrIs) {
				t.Fatalf("RemoveTracker = %v, want %v", err, tc.wantErrIs)
			}
			if got := c.exists("t1"); got != tc.wantExists {
				t.Errorf("tracker configured = %v, want %v", got, tc.wantExists)
			}
			if tc.wantExists && errors.Is(err, ErrRemovalPending) {
				t.Error("reported as pending although the tracker was kept")
			}
			if layer, err := db.Layer("t1", "api"); err != nil || len(layer) == 0 {
				t.Errorf("the failed removal deleted the history: %v, %v", layer, err)
			}

			commit = (*sql.Tx).Commit
			if err := db.FinishRemovals(); err != nil {
				t.Fatal(err)
			}
			layer, _ := db.Layer("t1", "api")
			if tc.wantExists && len(layer) == 0 {
				t.Error("FinishRemovals deleted the history of a tracker that was kept")
			}
			if !tc.wantExists && len(layer) != 0 {
				t.Errorf("FinishRemovals left the removed tracker's history: %v", layer)
			}
			var notes int
			if err := db.sql.QueryRow(`SELECT COUNT(*) FROM removed_trackers`).Scan(&notes); err != nil || notes != 0 {
				t.Errorf("removal notes left: %d, %v", notes, err)
			}
		})
	}
}
