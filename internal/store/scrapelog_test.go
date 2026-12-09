package store

import (
	"path/filepath"
	"testing"
	"time"
)

// An attempt the scrape log couldn't take is not forgotten: the reads the
// rate limits rest on fail until it is written, then count it.
func TestUnwrittenScrapeAttemptBlocksTheLimitsUntilWritten(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "yata.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.sql.Exec(`CREATE TRIGGER fail_scrape_log BEFORE INSERT ON scrape_log
		BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	if err := db.RecordScrape("t1", at, true, ""); err == nil {
		t.Fatal("RecordScrape succeeded with writes blocked")
	}
	if _, err := db.LastScrape("t1"); err == nil {
		t.Error("LastScrape read the log as complete while an attempt was missing from it")
	}
	if _, err := db.ScrapesSince("t1", at.Add(-time.Hour)); err == nil {
		t.Error("ScrapesSince read the log as complete while an attempt was missing from it")
	}
	// Another tracker's log is whole, so its reads are unaffected.
	if _, err := db.LastScrape("t2"); err != nil {
		t.Errorf("LastScrape of another tracker: %v", err)
	}

	if _, err := db.sql.Exec(`DROP TRIGGER fail_scrape_log`); err != nil {
		t.Fatal(err)
	}
	last, err := db.LastScrape("t1")
	if err != nil || last != at.Unix() {
		t.Errorf("LastScrape after writes recovered = %d, %v; want %d", last, err, at.Unix())
	}
	n, err := db.ScrapesSince("t1", at.Add(-time.Hour))
	if err != nil || n != 1 {
		t.Errorf("ScrapesSince after writes recovered = %d, %v; want 1 (written once)", n, err)
	}
}
