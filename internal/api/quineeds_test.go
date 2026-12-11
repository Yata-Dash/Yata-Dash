package api

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

const daySeconds = 24 * 60 * 60

// needDeps: Alpha (t1) asks for five days' seeding and spares its Elite rank
// the warnings; Beta (t2) gives no seed time. Every count is on.
func needDeps(t *testing.T, q *torrentQUI, instances ...int) *Deps {
	t.Helper()
	d := seedDeps(t, q, instances...)
	onlyDef(t, d, `{"schema_version":1,"key":"alpha","name":"Alpha","abbr":"AL","url":"https://alpha.example","type":"unit3d",
		"rules":{"min_seed_days":5},
		"groups":[{"name":"Member"},{"name":"Elite","perks":[{"icon":"fas fa-syringe","label":"Immune to automated HnR warnings"}]}]}`)
	s := d.Cfg.Settings()
	s.QUIAlertsEnabled = true
	if err := d.Cfg.UpdateSettings(s); err != nil {
		t.Fatal(err)
	}
	return d
}

// owing is one torrent downloaded from Alpha and seeded for a day.
func owing(hash, state string) seedTorrent {
	return seedTorrent{Hash: hash, Tracker: "https://tracker.alpha.example/announce", State: state, Progress: 1,
		Size: 10 * gib, Got: 10 * gib, Seeded: daySeconds}
}

func with(tor seedTorrent, change func(*seedTorrent)) seedTorrent {
	change(&tor)
	return tor
}

// wantNeeds refreshes and compares a tracker's stored counts, "" being none.
func wantNeeds(t *testing.T, d *Deps, id, needed, stopped string) {
	t.Helper()
	refreshQUI(d)
	merged, err := d.Stats.Merged(id)
	if err != nil {
		t.Fatal(err)
	}
	for field, want := range map[string]string{"qui_seed_needed": needed, "qui_seed_stopped": stopped} {
		got := ""
		if f, ok := merged[field]; ok {
			got = fmt.Sprint(f.Value)
		}
		if got != want {
			t.Errorf("%s %s = %q, want %q", id, field, got, want)
		}
	}
}

// barNeed is what an instance's bar is told, nil being nothing.
func barNeed(t *testing.T, d *Deps, id int) any {
	t.Helper()
	w := httptest.NewRecorder()
	quiStats(d)(w, httptest.NewRequest("GET", fmt.Sprintf("/api/qui/stats?id=%d", id), nil))
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body["need_seeding"]
}

func wantBar(t *testing.T, d *Deps, id int, want any) {
	t.Helper()
	if got := barNeed(t, d, id); !reflect.DeepEqual(got, want) {
		t.Errorf("instance %d's bar: need_seeding = %v, want %v", id, got, want)
	}
}

func bar(total, stopped float64, trackers ...any) any {
	if trackers == nil {
		return map[string]any{"total": total, "stopped": stopped, "trackers": nil}
	}
	return map[string]any{"total": total, "stopped": stopped, "trackers": trackers}
}

func TestQUICountsTorrentsThatStillNeedSeeding(t *testing.T) {
	q := newTorrentQUI(t)
	q.instances["1"] = []seedTorrent{
		owing("a", "stalledUP"),
		owing("b", "forcedUP"),
		with(owing("c", "downloading"), func(o *seedTorrent) { o.Progress, o.Got, o.Seeded = .5, 5*gib, 0 }),
		with(owing("d", "uploading"), func(o *seedTorrent) { o.Seeded = 5*daySeconds - 1 }),
		// Not being seeded.
		owing("e", "stoppedUP"), owing("f", "pausedUP"), owing("g", "queuedUP"), owing("h", "error"), owing("i", "missingFiles"),
		with(owing("j", "stoppedDL"), func(o *seedTorrent) { o.Progress, o.Got, o.Seeded = .5, 5*gib, 0 }),

		// Seeded for long enough.
		with(owing("k", "stoppedUP"), func(o *seedTorrent) { o.Seeded = 5 * daySeconds }),
		// Not downloaded: an upload, a cross-seed that needed a little, and
		// one file of many.
		with(owing("l", "stoppedUP"), func(o *seedTorrent) { o.Got = 0 }),
		with(owing("m", "stoppedUP"), func(o *seedTorrent) { o.Got = gib }),
		with(owing("n", "stoppedUP"), func(o *seedTorrent) { o.Size, o.Full, o.Got = gib, 100*gib, gib }),
		// Not there to be seeded.
		with(owing("o", "stoppedUP"), func(o *seedTorrent) { o.Health = "unregistered" }),
		with(owing("p", "stoppedUP"), func(o *seedTorrent) { o.Helper = "share" }),
		// On a tracker whose rule isn't known, and one that isn't here.
		with(owing("r", "stoppedUP"), func(o *seedTorrent) { o.Tracker = "https://beta.example/announce" }),
		with(owing("s", "stoppedUP"), func(o *seedTorrent) { o.Tracker = "https://elsewhere.example/announce" }),
	}
	q.instances["2"] = []seedTorrent{owing("t", "stoppedUP")}
	q.instances["3"] = nil
	d := needDeps(t, q, 1, 2, 3)
	wantBar(t, d, 1, nil) // nothing read yet
	wantNeeds(t, d, "t1", "11", "7")
	wantNeeds(t, d, "t2", "", "")
	one := func(total, stopped float64) any {
		return map[string]any{"name": "alpha", "total": total, "stopped": stopped}
	}
	wantBar(t, d, 1, bar(10, 6, one(10, 6)))
	wantBar(t, d, 2, bar(1, 1, one(1, 1)))
	wantBar(t, d, 3, bar(0, 0))

	// None left is a count of none, so an alert on it clears.
	q.instances["1"], q.instances["2"] = nil, nil
	wantNeeds(t, d, "t1", "0", "0")

	s := d.Cfg.Settings()
	s.QUIAlertsEnabled = false
	if err := d.Cfg.UpdateSettings(s); err != nil {
		t.Fatal(err)
	}
	wantBar(t, d, 1, nil)
	wantNeeds(t, d, "t1", "", "")
}

// A rank that gets no hit and run warnings owes nothing.
func TestQUISeedNeedIsNotCountedForAnImmuneRank(t *testing.T) {
	q := newTorrentQUI(t)
	q.instances["1"] = []seedTorrent{owing("a", "stoppedUP")}
	q.instances["2"] = nil
	d := needDeps(t, q, 1, 2)
	in := func(group, want string) {
		t.Helper()
		if err := d.Stats.SaveAPI("t1", map[string]any{"group": group}); err != nil {
			t.Fatal(err)
		}
		wantNeeds(t, d, "t1", want, want)
	}
	in("Member", "1")
	in("elite", "")
	in("Unheard Of", "1")
	delete(q.instances, "2") // an instance being down keeps no count for it either
	in("Elite", "")
}

// What qui can't say keeps the last count, rather than lowering it.
func TestQUISeedNeedIsKeptWhileUnread(t *testing.T) {
	q := newTorrentQUI(t)
	q.instances["1"] = []seedTorrent{owing("a", "stalledUP")}
	q.instances["2"] = []seedTorrent{owing("b", "stoppedUP")}
	d := needDeps(t, q, 1, 2)
	wantNeeds(t, d, "t1", "2", "1")
	two := bar(1, 1, map[string]any{"name": "alpha", "total": 1.0, "stopped": 1.0})

	delete(q.instances, "2")
	wantNeeds(t, d, "t1", "2", "1")

	// qBittorrent is starting up, and hasn't loaded everything.
	q.instances["2"] = []seedTorrent{with(owing("b", "checkingResumeData"), func(o *seedTorrent) { o.Seeded = 0 })}
	wantNeeds(t, d, "t1", "2", "1")
	wantBar(t, d, 2, two)

	q.instances["2"] = []seedTorrent{owing("b", "stalledUP")}
	wantNeeds(t, d, "t1", "2", "0")
}

// A qui that is set up in another's place starts from nothing.
func TestQUISeedNeedIsForgottenWithItsQUI(t *testing.T) {
	q := newTorrentQUI(t)
	q.instances["1"] = []seedTorrent{owing("a", "stoppedUP")}
	d := needDeps(t, q, 1)
	refreshQUI(d)
	from := quiConfOf(d.Cfg.Settings())
	other := newTorrentQUI(t)
	s := d.Cfg.Settings()
	s.QUIURL = other.URL
	if err := d.Cfg.UpdateSettings(s); err != nil {
		t.Fatal(err)
	}
	settleQUI(d, from)
	if n, ok := d.quiNeeds.get(1); ok {
		t.Errorf("the old qui's count stayed: %+v", n)
	}
	layer, err := d.DB.Layer("t1", string(models.SourceQUI))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := layer["qui_seed_needed"]; ok {
		t.Error("the old qui's count stayed in the tracker's stats")
	}
}
