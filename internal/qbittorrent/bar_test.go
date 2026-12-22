package qbittorrent

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/qbittorrent/qbittest"
	tc "github.com/Yata-Dash/Yata-Dash/internal/torrentclient"
)

// barClient reads s afresh on every call.
func barClient(s *qbittest.Server) *Client {
	c := clientOf(s)
	now := time.Unix(1_800_000_000, 0)
	c.now = func() time.Time { now = now.Add(time.Second); return now }
	return c
}

func wantBar(t *testing.T, c *Client, when string, want tc.Bar) {
	t.Helper()
	got, err := c.Bar()
	if err != nil {
		t.Fatalf("%s: %v", when, err)
	}
	space := func(p *int64) any {
		if p == nil {
			return nil
		}
		return *p
	}
	if space(got.FreeSpace) != space(want.FreeSpace) {
		t.Errorf("%s: free space %v, want %v", when, space(got.FreeSpace), space(want.FreeSpace))
	}
	got.FreeSpace, want.FreeSpace = nil, nil
	if got != want {
		t.Errorf("%s:\ngot  %+v\nwant %+v", when, got, want)
	}
}

func torrent(hash, state string, size int) qbittest.Torrent {
	return qbittest.Torrent{"hash": hash, "state": state, "size": size, "name": "made up " + hash}
}

func TestBarCountsEveryState(t *testing.T) {
	s := qbittest.New(t)
	for i, state := range []string{
		"uploading", "stalledUP", "forcedUP", "queuedUP",
		"downloading", "stalledDL", "forcedDL", "queuedDL", "metaDL", "forcedMetaDL",
		"stoppedUP", "stoppedDL", "pausedUP", "pausedDL",
		"checkingUP", "checkingDL", "checkingResumeData",
		"error", "missingFiles",
		"moving", "unknown",
	} {
		s.Torrents = append(s.Torrents, torrent(fmt.Sprint(i), state, 10))
	}
	s.Torrents[8]["size"] = -1 // a magnet link's
	wantBar(t, barClient(s), "every state", tc.Bar{Connection: "connected", Ratio: "-",
		Total: 21, Seeding: 4, Downloading: 6, Paused: 4, Checking: 3, Errored: 2, Size: 200})
}

// After the first answer only changes are sent, so what isn't mentioned stays.
func TestBarFollowsChanges(t *testing.T) {
	s := qbittest.New(t)
	s.Torrents = []qbittest.Torrent{torrent("a", "uploading", 1), torrent("b", "downloading", 2), torrent("c", "stoppedUP", 4)}
	s.State["up_info_speed"] = 100
	c := barClient(s)
	want := tc.Bar{Connection: "connected", Ratio: "-", UploadSpeed: 100, Total: 3, Seeding: 1, Downloading: 1, Paused: 1, Size: 7}
	wantBar(t, c, "at first", want)
	wantBar(t, c, "nothing changed", want)

	free := int64(5 << 30)
	s.Set(func(s *qbittest.Server) {
		s.Torrents = []qbittest.Torrent{torrent("a", "uploading", 1), torrent("b", "stalledUP", 2), torrent("d", "error", 8)}
		s.State["free_space_on_disk"], s.State["global_ratio"], s.State["use_alt_speed_limits"] = free, "2.50", true
	})
	want = tc.Bar{Connection: "connected", Ratio: "2.50", UploadSpeed: 100, AltLimits: true, FreeSpace: &free,
		Total: 3, Seeding: 2, Errored: 1, Size: 11}
	wantBar(t, c, "b finished, c went, d came", want)

	s.Restart()
	wantBar(t, c, "after a restart", want)
	if n := s.Logins(); n != 2 {
		t.Errorf("%d logins, want 2", n)
	}
}

// Another program with the same API key shares the session, and so moves its
// answers on: qBittorrent then sends everything again.
func TestBarSharesAnAPIKeysSession(t *testing.T) {
	s := qbittest.New(t)
	s.Version, s.Key = "v5.3.1", testKey
	s.Torrents = []qbittest.Torrent{torrent("a", "uploading", 1), torrent("b", "uploading", 2)}
	c, other := barClient(s), New(tc.Config{URL: s.URL, Password: testKey})
	other.now = c.now
	c.conf = other.conf
	for i := range 3 {
		s.Set(func(s *qbittest.Server) { s.Torrents = s.Torrents[:1+i%2] })
		if _, err := other.Bar(); err != nil {
			t.Fatal(err)
		}
		want := tc.Bar{Connection: "connected", Ratio: "-", Total: 1 + i%2, Seeding: 1 + i%2, Size: int64(1 + 2*(i%2))}
		wantBar(t, c, fmt.Sprint("turn ", i), want)
	}
}

// An answer that breaks off changes nothing, and the next one carries on.
func TestBarKeepsWhatItHadWhenAnAnswerBreaksOff(t *testing.T) {
	s := qbittest.New(t)
	s.Torrents = []qbittest.Torrent{torrent("a", "uploading", 1)}
	c := barClient(s)
	want := tc.Bar{Connection: "connected", Ratio: "-", Total: 1, Seeding: 1, Size: 1}
	wantBar(t, c, "at first", want)
	s.Set(func(s *qbittest.Server) {
		s.Reply = func(w http.ResponseWriter, r *http.Request) bool {
			fmt.Fprint(w, `{"full_update":true,"rid":9,"server_state":{"up_info_speed":7},"torrents":{"x":{"state":"error","size":9}`)
			return true
		}
	})
	if _, err := c.Bar(); err == nil {
		t.Fatal("half an answer was taken for a whole one")
	}
	s.Set(func(s *qbittest.Server) { s.Reply = nil })
	wantBar(t, c, "afterwards", want)
}

// A change to a torrent Yata was never told of means the copies have drifted
// apart: everything is asked for next.
func TestBarStartsOverWhenItHasDrifted(t *testing.T) {
	s := qbittest.New(t)
	s.Torrents = []qbittest.Torrent{torrent("a", "uploading", 1), torrent("b", "uploading", 2)}
	c := barClient(s)
	if _, err := c.Bar(); err != nil {
		t.Fatal(err)
	}
	delete(c.bar.torrents, "b")
	s.Set(func(s *qbittest.Server) { s.Torrents[1]["state"] = "stalledUP" })
	if _, err := c.Bar(); err != nil {
		t.Fatal(err)
	}
	wantBar(t, c, "the time after", tc.Bar{Connection: "connected", Ratio: "-", Total: 2, Seeding: 2, Size: 3})
}

// Several pages open at once cost one request between them.
func TestBarIsReadOnceForSeveralPages(t *testing.T) {
	s := qbittest.New(t)
	c := clientOf(s)
	now := time.Unix(1_800_000_000, 0)
	c.now = func() time.Time { return now }
	count := func() (n int) {
		for _, r := range s.Requests() {
			if strings.HasSuffix(r, "maindata") {
				n++
			}
		}
		return n
	}
	for range 4 {
		if _, err := c.Bar(); err != nil {
			t.Fatal(err)
		}
	}
	if n := count(); n != 1 {
		t.Errorf("%d reads within a moment, want 1", n)
	}
	now = now.Add(tc.BarFresh)
	if _, err := c.Bar(); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 2 {
		t.Errorf("%d reads after a second, want 2", n)
	}
}
