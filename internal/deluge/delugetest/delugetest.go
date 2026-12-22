// Package delugetest is a made-up Deluge Web UI for tests. It answers as 2.2.0
// was seen to, and as the source of 1.3.15 says.
package delugetest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

// Torrent is one torrent, under Deluge's names, and its "hash".
type Torrent map[string]any

// Server is a running fake. Once it is in use, change it through Set.
type Server struct {
	*httptest.Server

	Version  string // the daemon's; "2.2.0" when blank
	Pass     string
	Base     string   // the path its cookie is for; "/" when blank
	Daemons  []string // the IDs it can connect to
	Offline  bool     // no daemon answers
	Attached bool     // the Web UI is connected to its daemon
	Torrents []Torrent
	Stats    map[string]any
	// Reply, when set, may answer a call itself; false leaves it be.
	Reply func(w http.ResponseWriter, method string) bool

	mu       sync.Mutex
	calls    []string
	made     int
	sessions []string
}

// New starts a fake that wants a password, and is connected to its daemon.
func New(t testing.TB) *Server {
	t.Helper()
	s := &Server{Pass: "made-up-password", Daemons: []string{"d1"}, Attached: true,
		Stats: map[string]any{"download_rate": 0.0, "upload_rate": 0.0, "max_download": -1.0, "max_upload": -1.0,
			"has_incoming_connections": 1, "free_space": 0, "external_ip": nil}}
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

// EndSessions forgets every login.
func (s *Server) EndSessions() { s.Set(func(s *Server) { s.sessions = nil }) }

// Calls is every method called so far.
func (s *Server) Calls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls)
}

// Called is how often a method was.
func (s *Server) Called(method string) (n int) {
	for _, c := range s.Calls() {
		if c == method {
			n++
		}
	}
	return n
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.URL.Path != "/json" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var call struct {
		Method string
		Params []json.RawMessage
	}
	if json.NewDecoder(r.Body).Decode(&call) != nil || r.Header.Get("Content-Type") != "application/json" || call.Params == nil {
		fail(w, 5, "JSONException")
		return
	}
	s.calls = append(s.calls, call.Method)
	if s.Reply != nil && s.Reply(w, call.Method) {
		return
	}
	param := func(i int, v any) {
		if i < len(call.Params) {
			_ = json.Unmarshal(call.Params[i], v)
		}
	}
	if call.Method == "auth.login" {
		var pass string
		if param(0, &pass); pass != s.Pass {
			answer(w, false)
			return
		}
		s.made++
		id := fmt.Sprint("made-up-session-", s.made)
		s.sessions = append(s.sessions, id)
		http.SetCookie(w, &http.Cookie{Name: "_session_id", Value: id, Path: s.Base})
		answer(w, true)
		return
	}
	if cookie, err := r.Cookie("_session_id"); err != nil || !slices.Contains(s.sessions, cookie.Value) {
		fail(w, 1, "Not authenticated")
		return
	}
	old := strings.HasPrefix(s.Version, "1.")
	switch call.Method {
	case "web.connected":
		answer(w, s.Attached)
	case "web.get_hosts":
		hosts := [][]any{}
		for _, id := range s.Daemons {
			hosts = append(hosts, []any{id, "127.0.0.1", 58846, "localclient"})
		}
		answer(w, hosts)
	case "web.connect":
		var id string
		param(0, &id)
		if s.Attached = !s.Offline && slices.Contains(s.Daemons, id); s.Attached {
			answer(w, []string{"core.get_torrents_status", "daemon.get_version"})
			return
		}
		answer(w, nil)
	case "web.update_ui":
		if !s.Attached {
			answer(w, map[string]any{"connected": false, "torrents": nil, "filters": nil, "stats": map[string]any{"max_download": nil}})
			return
		}
		answer(w, map[string]any{"connected": true, "torrents": s.list(call.Params[0]), "stats": s.Stats,
			"filters": map[string]any{"state": []any{[]any{"All", len(s.Torrents)}}}})
	case "daemon.get_version", "daemon.info", "core.get_torrents_status":
		switch {
		case !s.Attached, call.Method == "daemon.get_version" && old, call.Method == "daemon.info" && !old:
			fail(w, 2, "Unknown method")
		case call.Method == "core.get_torrents_status":
			answer(w, s.list(call.Params[1]))
		case s.Version == "":
			answer(w, "2.2.0")
		default:
			answer(w, s.Version)
		}
	default:
		fail(w, 2, "Unknown method")
	}
}

// list is the torrents with only the keys asked for.
func (s *Server) list(keys json.RawMessage) map[string]Torrent {
	var want []string
	_ = json.Unmarshal(keys, &want)
	out := map[string]Torrent{}
	for _, t := range s.Torrents {
		some := Torrent{}
		for _, k := range want {
			if v, ok := t[k]; ok {
				some[k] = v
			}
		}
		out[fmt.Sprint(t["hash"])] = some
	}
	return out
}

func answer(w http.ResponseWriter, result any) {
	reply(w, map[string]any{"result": result, "error": nil, "id": 1})
}

func fail(w http.ResponseWriter, code int, message string) {
	reply(w, map[string]any{"result": nil, "error": map[string]any{"code": code, "message": message}, "id": 1})
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
