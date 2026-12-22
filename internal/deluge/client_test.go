package deluge

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/deluge/delugetest"
	tc "github.com/Yata-Dash/Yata-Dash/internal/torrentclient"
)

func clientOf(s *delugetest.Server) *Client { return New(tc.Config{URL: s.URL, Password: s.Pass}) }

// clocked reads the time from the returned pointer.
func clocked(c *Client) (*Client, *time.Time) {
	now := time.Unix(1_800_000_000, 0)
	c.now = func() time.Time { return now }
	return c, &now
}

func TestVersionSignsInOnce(t *testing.T) {
	for _, version := range []string{"1.3.15", "2.0.5", "2.2.0"} {
		s := delugetest.New(t)
		s.Version = version
		c := New(tc.Config{URL: s.URL + "/", Password: s.Pass})
		for range 3 {
			if v, err := c.Version(); err != nil || v != version {
				t.Fatalf("Version() = %q, %v; want %q", v, err, version)
			}
		}
		if n := s.Called("auth.login"); n != 1 {
			t.Errorf("%s: %d logins, want 1", version, n)
		}
	}
}

func TestAWrongPasswordIsTriedOnce(t *testing.T) {
	s := delugetest.New(t)
	c := New(tc.Config{URL: s.URL, Password: "wrong"})
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if _, err := c.Version(); !errors.Is(err, tc.ErrLogin) {
				t.Errorf("err = %v, want ErrLogin", err)
			}
			if _, err := c.Bar(); !errors.Is(err, tc.ErrLogin) {
				t.Errorf("bar err = %v, want ErrLogin", err)
			}
		})
	}
	wg.Wait()
	if n := len(s.Calls()); n != 1 {
		t.Errorf("%d calls, want 1: %v", n, s.Calls())
	}
}

func TestAnEndedSessionIsRenewed(t *testing.T) {
	s := delugetest.New(t)
	c := clientOf(s)
	for range 3 {
		if _, err := c.Torrents(); err != nil {
			t.Fatal(err)
		}
		s.EndSessions()
	}
	if n := s.Called("auth.login"); n != 3 {
		t.Errorf("%d logins, want 3", n)
	}
}

// Set up for a reverse proxy but asked directly, its cookie is for a path that
// isn't the one Yata asks.
func TestACookieForAnotherPath(t *testing.T) {
	s := delugetest.New(t)
	s.Base = "/deluge/"
	if _, err := clientOf(s).Version(); err != nil {
		t.Error(err)
	}
}

// After the daemon restarts, the Web UI stays without one until somebody opens
// it and picks it again.
func TestALostDaemonIsConnectedAgain(t *testing.T) {
	s := delugetest.New(t)
	s.Torrents = []delugetest.Torrent{{"hash": "a", "state": "Seeding"}}
	c, now := clocked(clientOf(s))
	for what, read := range map[string]func() error{
		"bar":      func() error { b, err := c.Bar(); return whole(b.Total, err) },
		"torrents": func() error { l, err := c.Torrents(); return whole(len(l.Torrents), err) },
	} {
		s.Set(func(s *delugetest.Server) { s.Attached = false })
		*now = now.Add(time.Minute)
		if err := read(); err != nil {
			t.Errorf("%s: %v", what, err)
		}
	}
	if n := s.Called("web.connect"); n != 2 {
		t.Errorf("connected %d times, want 2", n)
	}
	if _, err := c.Torrents(); err != nil || s.Called("web.connect") != 2 {
		t.Errorf("connected again while it was: %v", err)
	}
}

func whole(n int, err error) error {
	if err == nil && n != 1 {
		return fmt.Errorf("%d torrents, want 1", n)
	}
	return err
}

func TestADaemonThatIsOff(t *testing.T) {
	s := delugetest.New(t)
	s.Attached, s.Offline = false, true
	c, now := clocked(clientOf(s))
	for range 10 { // a bar is read every few seconds
		if _, err := c.Bar(); !errors.Is(err, ErrDaemon) {
			t.Fatalf("bar: %v, want ErrDaemon", err)
		}
		if _, err := c.Torrents(); !errors.Is(err, ErrDaemon) {
			t.Fatalf("torrents: %v, want ErrDaemon", err)
		}
		*now = now.Add(time.Second)
	}
	if n := s.Called("web.connect"); n != 1 {
		t.Errorf("tried to connect it %d times in ten seconds, want 1", n)
	}
	// Asked for torrents without a daemon, the real one may never answer.
	if n := s.Called("core.get_torrents_status"); n != 0 {
		t.Errorf("asked for torrents %d times", n)
	}
	// Connected by someone else, it is read at once.
	s.Set(func(s *delugetest.Server) { s.Offline, s.Attached = false, true })
	if _, err := c.Torrents(); err != nil {
		t.Errorf("once it is back: %v", err)
	}
	s.Set(func(s *delugetest.Server) { s.Attached = false })
	*now = now.Add(daemonWait)
	if _, err := c.Bar(); err != nil {
		t.Errorf("after the wait: %v", err)
	}
}

func TestWhichDaemonIsTheUsersChoice(t *testing.T) {
	for _, daemons := range [][]string{nil, {"d1", "d2"}} {
		s := delugetest.New(t)
		s.Attached, s.Daemons = false, daemons
		if _, err := clientOf(s).Version(); !errors.Is(err, ErrChoose) {
			t.Errorf("%d daemons: %v, want ErrChoose", len(daemons), err)
		}
		if n := s.Called("web.connect"); n != 0 {
			t.Errorf("%d daemons: connected to one", len(daemons))
		}
	}
}

func TestWhatIsWrongWithAnAddress(t *testing.T) {
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "<html>Sign in</html>") }))
	defer page.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"jsonrpc":"2.0","error":{"code":-32601,"message":"Method not found"},"id":1}`)
	}))
	defer other.Close()
	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{}`) }))
	defer empty.Close()
	moved := httptest.NewServer(http.RedirectHandler(page.URL, http.StatusFound))
	defer moved.Close()
	missing := httptest.NewServer(http.NotFoundHandler())
	defer missing.Close()
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	for name, is := range map[string]struct{ url, want string }{
		"a sign-in page in front": {page.URL, "not_deluge"},
		"another JSON-RPC server": {other.URL, "not_deluge"},
		"JSON that says nothing":  {empty.URL, "not_deluge"},
		"some other server":       {missing.URL, "not_deluge"},
		"a redirect":              {moved.URL, "redirected"},
		"nothing there":           {gone.URL, "connection_error"},
	} {
		if _, err := New(tc.Config{URL: is.url, Password: "x"}).Version(); err == nil || tc.Code(err) != is.want {
			t.Errorf("%s: %v, want %s", name, err, is.want)
		}
	}
}

func TestTorrents(t *testing.T) {
	const announce = "https://tracker.alpha.example/announce/x"
	s := delugetest.New(t)
	s.Torrents = []delugetest.Torrent{
		{"hash": "a", "name": "Some.Linux.ISO", "state": "Queued", "is_finished": true, "progress": 100.0, "total_wanted": 5,
			"total_size": 6, "all_time_download": 4, "ratio": 1.5, "seeding_time": 90, "time_added": 1_700_000_000.25, "private": true,
			"tracker": announce, "trackers": []any{map[string]any{"url": announce, "tier": 0}}, "tracker_status": "Error: Torrent not found"},
		{"hash": "b", "tracker": "", "trackers": []any{map[string]any{"url": announce}}, "state": "Downloading", "progress": 25.0},
	}
	got, err := clientOf(s).Torrents()
	if err != nil || len(got.Torrents) != 2 || got.NoHealth {
		t.Fatalf("%+v, %v", got, err)
	}
	slices.SortFunc(got.Torrents, func(a, b tc.Torrent) int { return int(a.Hash[0]) - int(b.Hash[0]) })
	want := tc.Torrent{Hash: "a", Name: "Some.Linux.ISO", Tracker: announce, TrackersCount: 1, State: "queuedUP", Progress: 1,
		Size: 5, TotalSize: 6, Downloaded: 4, Ratio: 1.5, SeedingTime: 90, AddedOn: 1_700_000_000, Health: tc.Unregistered}
	if got.Torrents[0] != want {
		t.Errorf("got  %+v\nwant %+v", got.Torrents[0], want)
	}
	// None of its trackers has worked since Deluge started.
	if b := got.Torrents[1]; b.Tracker != announce || b.Progress != .25 {
		t.Errorf("b = %+v", b)
	}
	s.Set(func(s *delugetest.Server) { s.Torrents = nil })
	if none, err := clientOf(s).Torrents(); err != nil || len(none.Torrents) != 0 {
		t.Errorf("no torrents: %v, %v", none, err)
	}
}

// Half a list is not a short list.
func TestAListCutShortIsAnError(t *testing.T) {
	s := delugetest.New(t)
	for body, want := range map[string]string{
		`{"result":{"a":{"name":"x"}`:                             "bad_reply",
		`{"result":{"a":{"name":"x"}}`:                            "bad_reply",
		`{"result":{"a":{"name":5}},"error":null}`:                "bad_reply",
		`{"result":null,"error":null}`:                            "bad_reply",
		`{"error":null,"id":1}`:                                   "bad_reply",
		`{"result":[],"error":null}`:                              "bad_reply",
		`{"result":null,"error":{"code":3,"message":"NoneType"}}`: "daemon_offline",
		`{"error":{"code":2,"message":"Unknown"},"result":null}`:  "daemon_offline",
	} {
		s.Set(func(s *delugetest.Server) {
			s.Reply = func(w http.ResponseWriter, method string) bool {
				if method != "core.get_torrents_status" {
					return false
				}
				fmt.Fprint(w, body)
				return true
			}
		})
		got, err := clientOf(s).Torrents()
		if err != nil && strings.Contains(err.Error(), "Unknown") {
			t.Errorf("%v: passes on what the server said, and so into the log", err)
		}
		if got.Torrents != nil || err == nil || tc.Code(err) != want {
			t.Errorf("%s: %v, %v; want %s", body, got, err, want)
		}
	}
}

func TestBar(t *testing.T) {
	s := delugetest.New(t)
	for i, state := range []string{"Seeding", "Queued", "Queued", "Paused", "Paused", "Checking", "Error", "Moving", "Downloading", "Allocating"} {
		s.Torrents = append(s.Torrents, delugetest.Torrent{"hash": fmt.Sprint(i), "state": state, "is_finished": i%2 == 0, "total_wanted": 10})
	}
	s.Stats["download_rate"], s.Stats["upload_rate"], s.Stats["max_upload"], s.Stats["free_space"] = 1.5, 2048.0, 100.0, int64(5<<30)
	c, now := clocked(clientOf(s))
	want := tc.Bar{Connection: "connected", DownloadSpeed: 1, UploadSpeed: 2048, UploadLimit: 100 << 10,
		Total: 10, Seeding: 1, Downloading: 2, Queued: 2, Paused: 2, Checking: 1, Errored: 1, Size: 100}
	read := func(when string) {
		t.Helper()
		got, err := c.Bar()
		if err != nil || got.FreeSpace == nil || *got.FreeSpace != 5<<30 {
			t.Fatalf("%s: %+v, %v", when, got, err)
		}
		if got.FreeSpace = nil; got != want {
			t.Errorf("%s:\ngot  %+v\nwant %+v", when, got, want)
		}
	}
	read("at first")
	s.Set(func(s *delugetest.Server) { s.Torrents = s.Torrents[:1]; s.Stats["has_incoming_connections"] = false })
	read("asked again at once") // several open pages
	if n := s.Called("web.update_ui"); n != 1 {
		t.Errorf("%d reads, want 1", n)
	}
	*now = now.Add(tc.BarFresh)
	want.Connection, want.Total, want.Seeding, want.Downloading, want.Queued, want.Paused, want.Checking, want.Errored, want.Size = "firewalled", 1, 1, 0, 0, 0, 0, 0, 10
	read("later")
	// 1.3 says true where 2 says 1.
	s.Set(func(s *delugetest.Server) { s.Stats["free_space"], s.Stats["has_incoming_connections"] = -1, true })
	*now = now.Add(tc.BarFresh)
	if b, err := c.Bar(); err != nil || b.FreeSpace != nil || b.Connection != "connected" {
		t.Errorf("free space it can't tell: %v, %s, %v", b.FreeSpace, b.Connection, err)
	}
}

func TestHealth(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	const gone, down, refused = "Error: Unregistered torrent", "Error: No connection could be made because the target machine actively refused it", "Error: Your account is disabled"
	for name, is := range map[string]struct {
		status   string
		trackers int
		worked   bool // one of them did
		public   bool
		age      time.Duration
		want     string
	}{
		"working":                      {"Announce OK", 1, true, false, 48 * time.Hour, ""},
		"working, with a notice":       {"Warning: Unregistered torrent soon", 1, true, false, 48 * time.Hour, ""},
		"no trackers":                  {"", 0, false, true, 48 * time.Hour, tc.Unsure},
		"not asked yet":                {"", 1, false, false, 48 * time.Hour, tc.Unsure},
		"being asked":                  {"Announce Sent", 1, true, false, 48 * time.Hour, tc.Unsure},
		"gone":                         {gone, 1, true, false, 48 * time.Hour, tc.Unregistered},
		"gone, public":                 {gone, 1, false, true, 48 * time.Hour, tc.Unregistered},
		"just added":                   {gone, 1, false, false, 59 * time.Minute, ""},
		"an hour old":                  {gone, 1, false, false, time.Hour, tc.Unregistered},
		"gone from one of two":         {gone, 2, true, false, 48 * time.Hour, tc.Unregistered},
		"not on one of a public's":     {gone, 2, true, true, 48 * time.Hour, ""},
		"down":                         {down, 1, true, false, 0, tc.TrackerDown},
		"one of two down, one working": {down, 2, true, false, 0, ""},
		"two down":                     {down, 2, false, false, 0, tc.TrackerDown},
		"refused":                      {refused, 1, false, false, 0, tc.TrackerError},
		"1.3, working":                 {"alpha.example: Announce OK", 1, true, false, 48 * time.Hour, ""},
		"1.3, being asked":             {"alpha.example: Announce Sent", 1, true, false, 48 * time.Hour, tc.Unsure},
		"a warning about an error":     {"Warning: Tracker Error: slow today", 1, true, false, 48 * time.Hour, ""},
		"1.3, a warning about one":     {"alpha.example: Warning: Tracker Error: slow today", 1, true, false, 48 * time.Hour, ""},
		"1.3, no host to name":         {": Announce Sent", 1, false, false, 48 * time.Hour, tc.Unsure},
		"an error without a message":   {"Error: ", 1, false, false, 48 * time.Hour, tc.TrackerError},
		"1.3, gone":                    {"alpha.example: " + gone, 1, false, false, 48 * time.Hour, tc.Unregistered},
	} {
		e := entry{TrackerStatus: is.status, Private: !is.public, Added: float64(now.Add(-is.age).Unix())}
		e.Trackers = make([]struct {
			URL string `json:"url"`
		}, is.trackers)
		if is.worked {
			e.Tracker = "https://tracker.alpha.example/announce/x"
		}
		if got := e.health(now); got != is.want {
			t.Errorf("%s: %q, want %q", name, got, is.want)
		}
	}
}

// While it asks again, Deluge has forgotten what the tracker said last.
func TestTroubleIsRememberedWhileAsked(t *testing.T) {
	s := delugetest.New(t)
	c := clientOf(s)
	for _, is := range []struct{ status, want string }{
		{"Announce Sent", ""}, {"Error: Unregistered torrent", tc.Unregistered}, {"Announce Sent", tc.Unregistered},
		{"", tc.Unregistered}, {"Announce OK", ""}, {"Announce Sent", ""},
	} {
		s.Set(func(s *delugetest.Server) {
			s.Torrents = []delugetest.Torrent{{"hash": "a", "tracker_status": is.status, "trackers": []any{map[string]any{"url": "https://x.example"}}}}
		})
		if l, err := c.Torrents(); err != nil || l.Torrents[0].Health != is.want {
			t.Errorf("%q: %+v, %v; want %q", is.status, l.Torrents, err, is.want)
		}
	}
}

// Yata changes nothing in Deluge: it calls these and no others.
func TestOnlyReads(t *testing.T) {
	for _, version := range []string{"1.3.15", "2.2.0"} {
		s := delugetest.New(t)
		s.Version, s.Attached = version, false
		c := clientOf(s)
		_, _ = c.Version()
		_, _ = c.Torrents()
		_, _ = c.Bar()
		allowed := []string{"auth.login", "web.connected", "web.get_hosts", "web.connect", "daemon.get_version", "daemon.info",
			"core.get_torrents_status", "web.update_ui"}
		for _, call := range s.Calls() {
			if !slices.Contains(allowed, call) {
				t.Errorf("called %s", call)
			}
		}
	}
}
