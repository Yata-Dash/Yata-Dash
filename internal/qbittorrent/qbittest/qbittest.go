// Package qbittest is a made-up qBittorrent for tests. It answers as the real
// ones do (read from the source of 4.6, 5.1 and 5.3), logins included.
package qbittest

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// Torrent is one torrent, under qBittorrent's names.
type Torrent map[string]any

// Server is a running fake. Once it is in use, change it through Set.
type Server struct {
	*httptest.Server

	Version  string // "v5.1.4" when blank; what depends on it follows
	User     string
	Pass     string
	Key      string // an API key it takes, from 5.2
	Open     bool   // lets anyone in without a login
	MaxFails int    // wrong logins before the address is blocked; 5 when 0
	Blocked  bool
	Torrents []Torrent
	State    map[string]any // server_state
	// Reply, when set, may answer a request itself; false leaves it be.
	Reply func(w http.ResponseWriter, r *http.Request) bool

	mu       sync.Mutex
	logins   int
	fails    int
	requests []string
	sessions map[string]*session
	made     int
}

// session is what sync/maindata has told one login so far.
type session struct {
	rid      int
	torrents map[string]Torrent
	server   map[string]any
}

// New starts a fake that wants alice and her password.
func New(t testing.TB) *Server {
	t.Helper()
	s := &Server{User: "alice", Pass: "made-up-password", sessions: map[string]*session{},
		State: map[string]any{"connection_status": "connected", "dl_info_speed": 0, "up_info_speed": 0, "dl_rate_limit": 0,
			"up_rate_limit": 0, "use_alt_speed_limits": false, "free_space_on_disk": 0, "global_ratio": "-"}}
	s.Server = httptest.NewServer(s)
	t.Cleanup(s.Close)
	return s
}

// Set changes the fake.
func (s *Server) Set(change func(*Server)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change(s)
}

// Restart forgets every session, as a restart does.
func (s *Server) Restart() { s.Set(func(s *Server) { s.sessions = map[string]*session{} }) }

// Logins is how many logins were tried.
func (s *Server) Logins() int { s.mu.Lock(); defer s.mu.Unlock(); return s.logins }

// Requests is every request so far, as "GET app/version".
func (s *Server) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.requests...)
}

func (s *Server) from(major, minor int) bool {
	var a, b int
	v := s.Version
	if v == "" {
		v = "v5.1.4"
	}
	_, _ = fmt.Sscanf(v, "v%d.%d", &a, &b)
	return a > major || a == major && b >= minor
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/api/v2/")
	s.requests = append(s.requests, r.Method+" "+path)
	if s.Reply != nil && s.Reply(w, r) {
		return
	}
	refuse := func(code int) { http.Error(w, http.StatusText(code), code) }
	if r.Header.Get("Origin") != "" || r.Header.Get("Referer") != "" {
		refuse(http.StatusUnauthorized) // the cross-site check, for an address it doesn't know as its own
		return
	}

	cookie := "SID"
	if s.from(5, 2) {
		cookie = "QBT_SID_8080"
	}
	var ses *session
	key, isKey := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	isKey = isKey && s.from(5, 2)
	start := func(id string) {
		ses = &session{torrents: map[string]Torrent{}, server: map[string]any{}}
		s.sessions[id] = ses
		if !isKey {
			http.SetCookie(w, &http.Cookie{Name: cookie, Value: id, Path: "/", HttpOnly: true})
		}
	}
	startNew := func() { s.made++; start("session-" + strconv.Itoa(s.made)) }
	switch {
	case isKey && s.Key != "" && key == s.Key:
		if ses = s.sessions[key]; ses == nil {
			start(key)
		}
	case !isKey:
		if c, err := r.Cookie(cookie); err == nil {
			ses = s.sessions[c.Value]
		}
		if ses == nil && s.Open {
			startNew()
		}
	}

	if path == "auth/login" {
		s.logins++
		ok := ses != nil
		switch {
		case ok:
		case s.Blocked:
			refuse(http.StatusForbidden)
			return
		case r.Method == http.MethodPost && r.PostFormValue("username") == s.User && r.PostFormValue("password") == s.Pass:
			startNew()
			s.fails, ok = 0, true
		default:
			most := s.MaxFails
			if most == 0 {
				most = 5
			}
			s.fails++
			s.Blocked = s.fails >= most
		}
		switch {
		case s.from(5, 2) && ok:
			w.WriteHeader(http.StatusNoContent)
		case s.from(5, 2):
			refuse(http.StatusUnauthorized)
		case ok:
			fmt.Fprint(w, "Ok.")
		default:
			fmt.Fprint(w, "Fails.")
		}
		return
	}
	if ses == nil {
		refuse(http.StatusForbidden)
		return
	}
	switch path {
	case "app/version":
		if s.Version == "" {
			fmt.Fprint(w, "v5.1.4")
			return
		}
		fmt.Fprint(w, s.Version)
	case "torrents/info":
		out := []Torrent{}
		for _, t := range s.Torrents {
			t = maps.Clone(t)
			if !s.from(5, 1) || r.URL.Query().Get("includeTrackers") != "true" {
				delete(t, "trackers")
			} else if t["trackers"] == nil {
				t["trackers"] = []any{}
			}
			out = append(out, t)
		}
		_ = json.NewEncoder(w).Encode(out)
	case "sync/maindata":
		rid, _ := strconv.Atoi(r.URL.Query().Get("rid"))
		_ = json.NewEncoder(w).Encode(s.sync(ses, rid))
	default:
		refuse(http.StatusNotFound)
	}
}

// sync answers with everything, or with what changed since the last answer
// when the caller has that one.
func (s *Server) sync(ses *session, rid int) map[string]any {
	full := rid == 0 || rid != ses.rid
	if full {
		ses.torrents, ses.server = map[string]Torrent{}, map[string]any{}
	}
	ses.rid++
	out := map[string]any{"rid": ses.rid, "categories": map[string]any{}, "tags": []string{"a tag"}}
	if full {
		out["full_update"] = true
	}
	now, changed := map[string]Torrent{}, map[string]Torrent{}
	for _, t := range s.Torrents {
		hash, _ := t["hash"].(string)
		t = maps.Clone(t)
		delete(t, "hash")
		delete(t, "trackers")
		now[hash] = t
		if d := differs(ses.torrents[hash], t); len(d) > 0 {
			changed[hash] = d
		}
	}
	var removed []string
	for hash := range ses.torrents {
		if now[hash] == nil {
			removed = append(removed, hash)
		}
	}
	if len(changed) > 0 {
		out["torrents"] = changed
	}
	if len(removed) > 0 {
		out["torrents_removed"] = removed
	}
	if d := differs(ses.server, s.State); len(d) > 0 {
		out["server_state"] = d
	}
	ses.torrents, ses.server = now, maps.Clone(s.State)
	return out
}

func differs(before, after map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range after {
		if old, had := before[k]; !had || !reflect.DeepEqual(old, v) {
			out[k] = v
		}
	}
	return out
}
