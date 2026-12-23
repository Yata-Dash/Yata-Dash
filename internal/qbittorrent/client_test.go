package qbittorrent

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

	"github.com/Yata-Dash/Yata-Dash/internal/qbittorrent/qbittest"
	tc "github.com/Yata-Dash/Yata-Dash/internal/torrentclient"
)

const testKey = "qbt_madeupmadeupmadeupmadeup1234"

// clientOf logs in to s as its own user.
func clientOf(s *qbittest.Server) *Client {
	return New(tc.Config{URL: s.URL, Username: s.User, Password: s.Pass})
}

func TestVersionSignsInOnce(t *testing.T) {
	for _, version := range []string{"v4.6.7", "v5.1.4", "v5.3.1"} {
		s := qbittest.New(t)
		s.Version = version
		c := New(tc.Config{URL: s.URL + "/", Username: s.User, Password: s.Pass})
		for range 3 {
			if v, err := c.Version(); err != nil || v != version {
				t.Fatalf("Version() = %q, %v; want %q", v, err, version)
			}
		}
		if n := s.Logins(); n != 1 {
			t.Errorf("%s: %d logins for three requests, want 1", version, n)
		}
	}
}

// A wrong login counts towards qBittorrent blocking Yata's address for an
// hour, for its own page too: it is tried once, however often Yata asks.
func TestAWrongLoginIsTriedOnce(t *testing.T) {
	for _, version := range []string{"v5.1.4", "v5.3.1"} {
		s := qbittest.New(t)
		s.Version = version
		c := New(tc.Config{URL: s.URL, Username: s.User, Password: "wrong"})
		var wg sync.WaitGroup
		for range 20 {
			wg.Go(func() {
				if _, err := c.Version(); !errors.Is(err, tc.ErrLogin) {
					t.Errorf("%s: err = %v, want tc.ErrLogin", version, err)
				}
				if _, err := c.Bar(); !errors.Is(err, tc.ErrLogin) {
					t.Errorf("%s: bar err = %v, want tc.ErrLogin", version, err)
				}
			})
		}
		wg.Wait()
		if n := s.Logins(); n != 1 {
			t.Errorf("%s: %d logins, want 1", version, n)
		}
	}
}

// A password changed in qBittorrent while Yata runs shows when the session
// ends, and is tried once like any other.
func TestAPasswordChangedLaterIsTriedOnce(t *testing.T) {
	s := qbittest.New(t)
	c := clientOf(s)
	if _, err := c.Version(); err != nil {
		t.Fatal(err)
	}
	s.Set(func(s *qbittest.Server) { s.Pass = "another-made-up-one" })
	s.Restart()
	for range 5 {
		if _, err := c.Version(); !errors.Is(err, tc.ErrLogin) {
			t.Fatalf("err = %v, want tc.ErrLogin", err)
		}
	}
	if n := s.Logins(); n != 2 {
		t.Errorf("%d logins, want 2: the first and one refused", n)
	}
}

func TestABlockedAddressIsLeftAloneForAWhile(t *testing.T) {
	s := qbittest.New(t)
	s.Blocked = true
	c := clientOf(s)
	now := time.Unix(1_800_000_000, 0)
	c.now = func() time.Time { return now }
	for range 5 {
		if _, err := c.Version(); !errors.Is(err, ErrBlocked) {
			t.Fatalf("err = %v, want ErrBlocked", err)
		}
	}
	if n := s.Logins(); n != 1 {
		t.Fatalf("%d logins while blocked, want 1", n)
	}
	s.Set(func(s *qbittest.Server) { s.Blocked = false })
	now = now.Add(blockedWait)
	if _, err := c.Version(); err != nil {
		t.Errorf("after the block ended: %v", err)
	}
}

// Sessions end when unused, and when qBittorrent restarts.
func TestAnEndedSessionIsRenewed(t *testing.T) {
	s := qbittest.New(t)
	c := clientOf(s)
	for range 3 {
		if _, err := c.Version(); err != nil {
			t.Fatal(err)
		}
		s.Restart()
	}
	if n := s.Logins(); n != 3 {
		t.Errorf("%d logins, want 3", n)
	}
}

// Requests that find the session ended together renew it once between them.
func TestSessionsAreRenewedOnce(t *testing.T) {
	s := qbittest.New(t)
	c := clientOf(s)
	if _, err := c.signIn(0); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if n, err := c.signIn(1); n != 2 || err != nil {
				t.Errorf("signIn(1) = %d, %v; want session 2", n, err)
			}
		})
	}
	wg.Wait()
	if n := s.Logins(); n != 2 {
		t.Errorf("%d logins, want 2", n)
	}
}

// A connection that fails says nothing about the login, so it is tried again.
func TestUnreachableIsTriedAgain(t *testing.T) {
	s := qbittest.New(t)
	down := true
	s.Reply = func(w http.ResponseWriter, _ *http.Request) bool {
		if down {
			panic(http.ErrAbortHandler)
		}
		return false
	}
	c := clientOf(s)
	if _, err := c.Version(); !errors.Is(err, tc.ErrUnreachable) {
		t.Fatalf("err = %v, want tc.ErrUnreachable", err)
	}
	s.Set(func(*qbittest.Server) { down = false })
	if _, err := c.Version(); err != nil {
		t.Errorf("once it is back: %v", err)
	}
}

func TestAPIKey(t *testing.T) {
	s := qbittest.New(t)
	s.Version, s.Key = "v5.3.1", testKey
	// With a username typed as well, which it doesn't need.
	for _, user := range []string{"", "alice"} {
		c := New(tc.Config{URL: s.URL, Username: user, Password: testKey})
		if v, err := c.Version(); err != nil || v != "v5.3.1" {
			t.Errorf("username %q: %q, %v", user, v, err)
		}
	}
	other := New(tc.Config{URL: s.URL, Password: testKey[:len(testKey)-1] + "5"})
	if _, err := other.Version(); !errors.Is(err, ErrKey) {
		t.Errorf("another key: err = %v, want ErrKey", err)
	}
	s.Set(func(s *qbittest.Server) { s.Version = "v5.1.4" }) // takes no keys
	if _, err := New(tc.Config{URL: s.URL, Password: testKey}).Version(); !errors.Is(err, ErrKey) {
		t.Errorf("5.1: err = %v, want ErrKey", err)
	}
	if n := s.Logins(); n != 0 {
		t.Errorf("%d logins with a key, want none", n)
	}
}

func TestWithoutALogin(t *testing.T) {
	s := qbittest.New(t)
	c := New(tc.Config{URL: s.URL})
	if _, err := c.Version(); !errors.Is(err, ErrLoginNeeded) {
		t.Errorf("closed: err = %v, want ErrLoginNeeded", err)
	}
	s.Set(func(s *qbittest.Server) { s.Open = true })
	if _, err := c.Version(); err != nil {
		t.Errorf("open: %v", err)
	}
	// A password with no username can't work, so it isn't sent.
	before := len(s.Requests())
	if _, err := New(tc.Config{URL: s.URL, Password: "made-up-password"}).Version(); !errors.Is(err, ErrLoginNeeded) {
		t.Errorf("no username: err = %v, want ErrLoginNeeded", err)
	}
	if n := len(s.Requests()); n != before {
		t.Errorf("%d requests for a login that is missing its username", n-before)
	}
}

// An address missing from "Server domains" is refused before the login is looked
// at. That is no wrong login: once it is added there, Yata gets in by itself.
func TestARefusedAddressIsNoWrongLogin(t *testing.T) {
	for _, version := range []string{"v5.1.4", "v5.3.1"} {
		s := qbittest.New(t)
		s.Version = version
		refuse := func(w http.ResponseWriter, _ *http.Request) bool {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return true
		}
		s.Reply = refuse
		c := New(tc.Config{URL: s.URL, Username: s.User, Password: s.Pass})
		if _, err := c.Version(); !errors.Is(err, ErrAddress) {
			t.Errorf("%s: err = %v, want ErrAddress", version, err)
		}
		s.Set(func(s *qbittest.Server) { s.Reply = nil })
		if _, err := c.Version(); err != nil {
			t.Errorf("%s, address added: %v", version, err)
		}
		s.Set(func(s *qbittest.Server) { s.Reply = refuse }) // with a session
		if _, err := c.Version(); !errors.Is(err, ErrAddress) {
			t.Errorf("%s, signed in: err = %v, want ErrAddress", version, err)
		}
	}
}

// With an API key a refused address looks the same, and a key it doesn't know
// doesn't: 403 up to 5.3, and a 401 that asks for one after it.
func TestARefusedAddressIsNoWrongKey(t *testing.T) {
	s := qbittest.New(t)
	s.Version, s.Key = "v5.3.1", testKey
	c := New(tc.Config{URL: s.URL, Password: testKey})
	for challenge, want := range map[string]error{"": ErrAddress, `Bearer realm="qBittorrent", error="invalid_token"`: ErrKey, `Basic realm="proxy"`: ErrProxyLogin} {
		s.Set(func(s *qbittest.Server) { s.Reply = unauthorized(challenge) })
		if _, err := c.Version(); !errors.Is(err, want) {
			t.Errorf("challenge %q: err = %v, want %v", challenge, err, want)
		}
	}
}

// When nothing says whether a 401 was about the login or the address, the
// password isn't sent again until something does.
func TestAnUnclearRefusalIsAskedAboutAgain(t *testing.T) {
	unclear := map[string]func(http.ResponseWriter){
		"a lost connection": func(http.ResponseWriter) { panic(http.ErrAbortHandler) },
		"a proxy's 502":     func(w http.ResponseWriter) { http.Error(w, "", http.StatusBadGateway) },
		"a proxy's 401":     func(w http.ResponseWriter) { unauthorized(`Basic realm="proxy"`)(w, nil) },
		"a bare 401":        func(w http.ResponseWriter) { unauthorized("")(w, nil) },
	}
	for name, answer := range unclear {
		for _, wrong := range []bool{false, true} {
			s := qbittest.New(t)
			s.Version = "v5.3.1"
			s.Reply = func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path == "/api/v2/auth/login" {
					return unauthorized("")(w, r)
				}
				answer(w)
				return true
			}
			conf := tc.Config{URL: s.URL, Username: s.User, Password: s.Pass}
			if wrong {
				conf.Password = "wrong"
			}
			c := New(conf)
			logins := func() (n int) {
				for _, r := range s.Requests() {
					if r == "POST auth/login" {
						n++
					}
				}
				return n
			}
			for range 5 {
				if _, err := c.Version(); err == nil || errors.Is(err, tc.ErrLogin) {
					t.Errorf("%s: err = %v, want what stands in the way", name, err)
				}
			}
			if n := logins(); n != 1 {
				t.Errorf("%s: the password was sent %d times, want 1", name, n)
			}

			s.Set(func(s *qbittest.Server) { s.Reply = nil })
			for range 5 {
				if _, err := c.Version(); wrong != errors.Is(err, tc.ErrLogin) || !wrong && err != nil {
					t.Errorf("%s gone, wrong password %v: err = %v", name, wrong, err)
				}
			}
			if n := logins(); n != 2 {
				t.Errorf("%s gone: the password was sent %d times in all, want 2", name, n)
			}
		}
	}
}

// unauthorized answers everything with 401, asking for a login when challenge
// is set.
func unauthorized(challenge string) func(http.ResponseWriter, *http.Request) bool {
	return func(w http.ResponseWriter, _ *http.Request) bool {
		if challenge != "" {
			w.Header().Set("WWW-Authenticate", challenge)
		}
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return true
	}
}

func TestWhatIsWrongWithAnAddress(t *testing.T) {
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "<html>Sign in</html>") }))
	defer page.Close()
	moved := httptest.NewServer(http.RedirectHandler(page.URL, http.StatusFound))
	defer moved.Close()
	missing := httptest.NewServer(http.NotFoundHandler())
	defer missing.Close()
	secure := httptest.NewTLSServer(http.NotFoundHandler())
	defer secure.Close()
	secure.Config.ErrorLog = nil
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "", http.StatusBadGateway) }))
	defer broken.Close()
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	for _, is := range []struct{ name, url, want string }{
		{"a sign-in page in front", page.URL, "not_qbittorrent"},
		{"a redirect", moved.URL, "redirected"},
		{"some other server", missing.URL, "not_qbittorrent"},
		{"an untrusted certificate", secure.URL, "bad_certificate"},
		{"a proxy with nothing behind it", broken.URL, "http_502"},
		{"nothing there", gone.URL, "connection_error"},
	} {
		_, err := New(tc.Config{URL: is.url, Username: "alice", Password: "x"}).Version()
		if err == nil || tc.Code(err) != is.want {
			t.Errorf("%s: %v, want %s", is.name, err, is.want)
		}
	}
}

func TestTorrents(t *testing.T) {
	s := qbittest.New(t)
	s.Torrents = []qbittest.Torrent{
		{"hash": "a", "name": "Some.Linux.ISO", "tracker": "https://tracker.alpha.example/announce/x", "trackers_count": 1,
			"state": "stalledUP", "progress": 1, "size": 5, "total_size": 6, "downloaded": 4, "ratio": 1.5, "seeding_time": 90,
			"added_on": 1_700_000_000, "category": "not read", "trackers": []any{map[string]any{"url": "https://tracker.alpha.example/announce/x", "status": 4, "tier": 0, "msg": "Torrent not found"}}},
		{"hash": "b", "state": "metaDL", "size": -1},
	}
	got, err := clientOf(s).Torrents()
	if err != nil || len(got.Torrents) != 2 {
		t.Fatalf("%d torrents, %v", len(got.Torrents), err)
	}
	want := tc.Torrent{Hash: "a", Name: "Some.Linux.ISO", Tracker: "https://tracker.alpha.example/announce/x", TrackersCount: 1,
		State: "stalledUP", Progress: 1, Size: 5, TotalSize: 6, Downloaded: 4, Ratio: 1.5, SeedingTime: 90, AddedOn: 1_700_000_000, Health: tc.Unregistered}
	if a := got.Torrents[0]; a != want {
		t.Errorf("got  %+v\nwant %+v", a, want)
	}
	if got.NoHealth {
		t.Error("a torrent with no trackers reads as a version that can't list them")
	}
	s.Set(func(s *qbittest.Server) { s.Version = "v5.0.5" })
	if old, err := clientOf(s).Torrents(); err != nil || !old.NoHealth || old.Torrents[0].Health != "" {
		t.Errorf("before 5.1: %+v, %v; want no health", old, err)
	}
	s.Set(func(s *qbittest.Server) { s.Torrents = nil })
	if none, err := clientOf(s).Torrents(); err != nil || none.NoHealth || len(none.Torrents) != 0 {
		t.Errorf("no torrents: %v, %v", none, err)
	}
}

// Half a list is not a short list: every torrent missing from it would look
// like one no longer seeded.
func TestAListCutShortIsAnError(t *testing.T) {
	s := qbittest.New(t)
	for body, want := range map[string]string{
		`[{"hash":"a","size":1},`:          "bad_reply",
		`[{"hash":"a","size":1}`:           "bad_reply",
		`[{"hash":"a","si`:                 "bad_reply",
		``:                                 "bad_reply",
		`{"error":"no"}`:                   "bad_reply",
		`[{"hash":"a","size":"a string"}]`: "bad_reply",
		`<html></html>`:                    "bad_reply",
	} {
		s.Set(func(s *qbittest.Server) {
			s.Reply = func(w http.ResponseWriter, r *http.Request) bool {
				if !strings.HasSuffix(r.URL.Path, "/torrents/info") {
					return false
				}
				fmt.Fprint(w, body)
				return true
			}
		})
		if got, err := clientOf(s).Torrents(); got.Torrents != nil || err == nil || tc.Code(err) != want {
			t.Errorf("%s: %v, %v; want %s", body, got, err, want)
		}
	}
	// The connection drops half way.
	s.Set(func(s *qbittest.Server) {
		s.Reply = func(w http.ResponseWriter, r *http.Request) bool {
			if !strings.HasSuffix(r.URL.Path, "/torrents/info") {
				return false
			}
			w.Header().Set("Content-Length", "1000")
			fmt.Fprint(w, `[{"hash":"a"},`)
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		}
	})
	if got, err := clientOf(s).Torrents(); got.Torrents != nil || err == nil {
		t.Errorf("a dropped connection: %v, %v", got, err)
	}
}

// Yata only reads: apart from the login, nothing it sends is a POST, and
// every path is one of these.
func TestOnlyReads(t *testing.T) {
	s := qbittest.New(t)
	c := clientOf(s)
	_, _ = c.Version()
	_, _ = c.Torrents()
	_, _ = c.Bar()
	allowed := []string{"POST auth/login", "GET app/version", "GET torrents/info", "GET sync/maindata"}
	for _, r := range s.Requests() {
		if !slices.Contains(allowed, r) {
			t.Errorf("sent %s", r)
		}
	}
}
