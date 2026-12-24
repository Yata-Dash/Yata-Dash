package api

import (
	"testing"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/store"
	"github.com/Yata-Dash/Yata-Dash/internal/version"
)

// One notice per version. The daily check runs every day; the store's unread
// guard only holds until the notice is read, so a read notice must still stop
// the same version being raised again tomorrow — and a newer one must get
// through.
func TestAppUpdateIsAnnouncedOncePerVersion(t *testing.T) {
	d := testDeps(t)
	status := func(latest string) updateStatus {
		return updateStatus{App: updateComponent{Current: "Beta-20260901", Latest: latest, Available: latest != ""}}
	}
	count := func() int {
		_, n, err := d.DB.Alerts(store.AlertQuery{TrackerID: "app"})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}

	announceAppUpdate(d, status(""))
	if count() != 0 {
		t.Fatal("nothing available must raise nothing")
	}
	announceAppUpdate(d, status("Beta-20260910"))
	announceAppUpdate(d, status("Beta-20260910"))
	if count() != 1 {
		t.Fatalf("same version twice → %d alerts, want 1", count())
	}
	// Read it, then "the next day" the check finds the same version.
	first, _, _ := d.DB.Alerts(store.AlertQuery{TrackerID: "app"})
	if err := d.DB.MarkAlertsRead([]int64{first[0].ID}, time.Now()); err != nil {
		t.Fatal(err)
	}
	announceAppUpdate(d, status("Beta-20260910"))
	if count() != 1 {
		t.Fatalf("same version after reading → %d alerts, want 1", count())
	}
	announceAppUpdate(d, status("Beta-20260915"))
	if count() != 1 {
		t.Fatalf("newer version → %d alerts, want only its own", count())
	}
	alerts, _, _ := d.DB.Alerts(store.AlertQuery{TrackerID: "app"})
	if alerts[0].URL != releasesURL || alerts[0].Title != "Yata Beta-20260915 is available" {
		t.Errorf("newest = %+v", alerts[0])
	}

	// The 0915 notice is still unread when 0920 arrives. The store allows one
	// unread per origin, so if it stayed, the newer one would be silently
	// dropped and the panel would go on pointing at the old release.
	announceAppUpdate(d, status("Beta-20260920"))
	alerts, _, _ = d.DB.Alerts(store.AlertQuery{TrackerID: "app"})
	if len(alerts) != 1 || alerts[0].Title != "Yata Beta-20260920 is available" || alerts[0].ReadAt != 0 {
		t.Fatalf("newer version behind an unread notice: %+v", alerts)
	}
}

// A notice the user has cleared says nothing new the next day either.
func TestClearedUpdateNoticeStaysCleared(t *testing.T) {
	d := testDeps(t)
	check := func(latest string, want int) {
		t.Helper()
		announceAppUpdate(d, updateStatus{App: updateComponent{Current: "Beta-20260901", Latest: latest, Available: true}})
		_, n, err := d.DB.Alerts(store.AlertQuery{})
		if err != nil {
			t.Fatal(err)
		}
		if n != want {
			t.Fatalf("a check that finds %s leaves %d alerts, want %d", latest, n, want)
		}
	}
	check("Beta-20260910", 1)
	last, _ := d.DB.LatestAlert(updateRuleID)
	if err := d.DB.DeleteAlert(last.ID); err != nil {
		t.Fatal(err)
	}
	check("Beta-20260910", 0)
	check("Beta-20260915", 1)
	last, _ = d.DB.LatestAlert(updateRuleID)
	if err := d.DB.ClearAlerts(store.AlertQuery{}, last.ID); err != nil {
		t.Fatal(err)
	}
	check("Beta-20260915", 0)
	check("Beta-20260920", 1)
}

// Read or not, and with those of versions before it, which an older Yata kept.
// Other alerts stay.
func TestUpdateNoticeGoesOnceUpdated(t *testing.T) {
	for latest, gone := range map[string]bool{
		"Beta-20200101": true, version.Version: true, version.Version + "a": false, "Beta-20990101": false, "0": false,
	} {
		for _, read := range []bool{true, false} {
			d := testDeps(t)
			for _, a := range []store.Alert{
				{At: 1, RuleID: updateRuleID, Title: "Yata Beta-20190201 is available"}, {At: 2, RuleID: "other"},
			} {
				if err := d.DB.AddAlert(a); err != nil {
					t.Fatal(err)
				}
			}
			if err := d.DB.MarkAlertsRead(nil, time.Now()); err != nil {
				t.Fatal(err)
			}
			if err := d.DB.AddAlert(store.Alert{At: 3, RuleID: updateRuleID, Title: "Yata " + latest + " is available"}); err != nil {
				t.Fatal(err)
			}
			if read {
				if err := d.DB.MarkAlertsRead(nil, time.Now()); err != nil {
					t.Fatal(err)
				}
			}
			DropUpdateNotice(d)
			if last, ok := d.DB.LatestAlert(updateRuleID); ok == gone {
				t.Errorf("the notice of %s, on %s, read %v: %+v, want gone %v", latest, version.Version, read, last, gone)
			}
			if _, ok := d.DB.LatestAlert("other"); !ok {
				t.Error("another rule's alert went too")
			}
		}
	}
	DropUpdateNotice(testDeps(t)) // none
}
