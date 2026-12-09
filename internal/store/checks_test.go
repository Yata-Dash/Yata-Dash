package store

import (
	"path/filepath"
	"testing"
)

// A recorded outcome is one row per channel, replaced on the next attempt,
// and it is still there after the database is closed and reopened — which is
// the whole reason it is in the store rather than in memory.
func TestChecksReplaceAndSurviveReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	must := func(c Check) {
		t.Helper()
		if err := db.RecordCheck(c); err != nil {
			t.Fatal(err)
		}
	}
	must(Check{TrackerID: "a", Channel: "api", At: 100, Status: "ok", Fields: 12, Source: "refresh"})
	must(Check{TrackerID: "a", Channel: "scrape", At: 101, Status: "fail", Detail: "session_expired", Source: "refresh"})
	must(Check{TrackerID: "a", Channel: "api", At: 200, Status: "fail", Detail: "http_500", Source: "test"})
	db.Close()

	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	all, err := db.Checks()
	if err != nil {
		t.Fatal(err)
	}
	api := all["a"]["api"]
	if api.Status != "fail" || api.Detail != "http_500" || api.At != 200 || api.Source != "test" {
		t.Errorf("api row not replaced by the later attempt: %+v", api)
	}
	if scr := all["a"]["scrape"]; scr.Status != "fail" || scr.Detail != "session_expired" || scr.At != 101 {
		t.Errorf("scrape row = %+v", scr)
	}
	if err := db.DeleteTracker("a"); err != nil {
		t.Fatal(err)
	}
	if all, _ = db.Checks(); len(all["a"]) != 0 {
		t.Errorf("rows survived DeleteTracker: %+v", all["a"])
	}
}

// An outcome that can't be written is still returned, until a later write for
// the same channel succeeds; a removal drops it with the tracker.
func TestUnwrittenCheckIsReturnedUntilWritten(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.RecordCheck(Check{TrackerID: "a", Channel: "api", At: 100, Status: "ok", Source: "test"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.sql.Exec(`CREATE TRIGGER full BEFORE INSERT ON tracker_checks
		BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	unstored := Check{TrackerID: "a", Channel: "api", At: 200, Status: "ok", Detail: "store_error", Source: "test"}
	if err := db.RecordCheck(unstored); err == nil {
		t.Fatal("RecordCheck succeeded through the trigger")
	}
	if all, err := db.Checks(); err != nil || all["a"]["api"] != unstored {
		t.Errorf("Checks = %+v, %v; want the unwritten outcome", all["a"]["api"], err)
	}

	if _, err := db.sql.Exec(`DROP TRIGGER full`); err != nil {
		t.Fatal(err)
	}
	later := Check{TrackerID: "a", Channel: "api", At: 300, Status: "fail", Detail: "http_500", Source: "refresh"}
	if err := db.RecordCheck(later); err != nil {
		t.Fatal(err)
	}
	if all, _ := db.Checks(); all["a"]["api"] != later {
		t.Errorf("after a write that worked: %+v, want %+v", all["a"]["api"], later)
	}
	if len(db.unwrittenChecks) != 0 {
		t.Errorf("still kept: %+v", db.unwrittenChecks)
	}

	if _, err := db.sql.Exec(`CREATE TRIGGER full BEFORE INSERT ON tracker_checks
		BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	_ = db.RecordCheck(unstored)
	if err := db.DeleteTracker("a"); err != nil {
		t.Fatal(err)
	}
	if all, _ := db.Checks(); len(all["a"]) != 0 {
		t.Errorf("a deleted tracker's unwritten outcome is still returned: %+v", all["a"])
	}
}
