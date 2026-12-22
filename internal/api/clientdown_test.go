package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/config"
	"github.com/Yata-Dash/Yata-Dash/internal/deluge/delugetest"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/qbittorrent/qbittest"
	"github.com/Yata-Dash/Yata-Dash/internal/store"
)

// noticesOf lists the notification centre's notices, oldest first, with a *
// on those unread.
func noticesOf(t *testing.T, d *Deps) []string {
	t.Helper()
	rows, _, err := d.DB.Alerts(store.AlertQuery{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, a := range rows {
		mark := ""
		if a.ReadAt == 0 {
			mark = "*"
		}
		out = append(out, a.Title+mark)
	}
	slices.Reverse(out)
	return out
}

func wantNotices(t *testing.T, d *Deps, when string, want ...string) {
	t.Helper()
	if got := noticesOf(t, d); !slices.Equal(got, want) {
		t.Errorf("%s: notices %q, want %q", when, got, want)
	}
}

// A client that restarts misses one refresh, which is nothing to report. The
// notice needs no setting up, and none of the torrent stats switched on.
func TestClientDownSaysItOnceAndWhenItIsBack(t *testing.T) {
	s := newDeluge(t)
	d := delugeDeps(t, s)
	setStored(t, d, func(set *models.Settings) {
		set.QUIAlertsEnabled, set.QUISeedTimeEstimate, set.QUISeedsizeMode = false, false, "off"
	})
	offline := func(on bool) {
		s.Set(func(s *delugetest.Server) { s.Attached, s.Offline = !on, on })
		d.direct = directHolder{} // it waits half a minute before it asks again
	}
	cycle := func(n int) {
		for range n {
			watchClients(d)
			d.direct = directHolder{}
		}
	}
	cycle(2)
	wantNotices(t, d, "while it answers")
	for range 3 {
		offline(true)
		cycle(1)
		offline(false)
		cycle(1)
	}
	wantNotices(t, d, "after three short breaks")

	offline(true)
	cycle(2)
	wantNotices(t, d, "after two refreshes", "Deluge is down*")
	cycle(3)
	wantNotices(t, d, "while it stays down", "Deluge is down*")
	offline(false)
	cycle(2)
	wantNotices(t, d, "once it is back", "Deluge is down", "Deluge is back*")
	offline(true)
	cycle(2)
	wantNotices(t, d, "down again", "Deluge is down", "Deluge is back", "Deluge is down*")
}

// quiWith serves qui's list of instances: JSON, or a status when it is a number.
func quiWith(t *testing.T, d *Deps) (answer *string) {
	t.Helper()
	answer = new(string)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var status int
		if n, _ := fmt.Sscan(*answer, &status); n == 1 {
			w.WriteHeader(status)
			return
		}
		if r.URL.Path != "/api/instances" || r.Header.Get("X-API-Key") != "made-up-key" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, *answer)
	}))
	t.Cleanup(s.Close)
	setStored(t, d, clientsAre(quiAt(s.URL, "made-up-key", 1, 2)))
	return answer
}

// With qui down its instances can't be told: one notice, not three. Neither is
// one that qui itself has switched off, or no longer has, reported as down.
func TestClientDownThroughQUI(t *testing.T) {
	d := testDeps(t)
	answer := quiWith(t, d)
	both := func(one, two string) string {
		return `[{"id":1,"name":"Alice","isActive":true,` + one + `},{"id":2,"name":"Bob",` + two + `},{"id":3,"name":"Carol","connected":false}]`
	}
	for i, step := range []struct {
		answer string
		want   []string
	}{
		{both(`"connected":true`, `"connected":true`), nil},
		{both(`"connected":true`, `"connected":false`), []string{"Bob (in qui) is down*"}},
		{"502", []string{"Bob (in qui) is down*", "Yata can\u2019t read qui*"}},
		{both(`"connected":true`, `"connected":false`), []string{"Bob (in qui) is down*", "Yata can\u2019t read qui", "qui is back*"}},
		{both(`"connected":true`, `"connected":true`), []string{"Bob (in qui) is down", "Yata can\u2019t read qui", "qui is back*", "Bob (in qui) is back*"}},
	} {
		*answer = step.answer
		watchClients(d)
		watchClients(d)
		wantNotices(t, d, fmt.Sprint("step ", i), step.want...)
	}

	d = testDeps(t)
	answer = quiWith(t, d)
	for _, a := range []string{both(`"connected":false,"isActive":false`, `"connected":true`), `[]`} {
		*answer = strings.Replace(a, `"isActive":true,`, "", 1)
		watchClients(d)
		watchClients(d)
		wantNotices(t, d, a)
	}
	*answer = "401"
	watchClients(d)
	watchClients(d)
	wantNotices(t, d, "a refused key", "Yata can\u2019t read qui*")
}

// A client that is switched off is nobody's to report on, nor asked.
func TestClientDownWatchesOnlyWhatIsOn(t *testing.T) {
	d := testDeps(t)
	if got := clientStates(d, d.Cfg.Settings()); len(got) != 0 {
		t.Errorf("a fresh install watches %+v", got)
	}
	answer := quiWith(t, d)
	*answer = "502"
	setStored(t, d, func(s *models.Settings) { s.TorrentClients[0].Enabled = false })
	if got := clientStates(d, d.Cfg.Settings()); len(got) != 0 {
		t.Errorf("a qui switched off is watched: %+v", got)
	}
}

func TestClientDownSaysWhatIsWrong(t *testing.T) {
	for code, want := range map[string]string{
		"connection_error": "Is it running?", "daemon_offline": "deluged", "daemon_not_chosen": "Connection Manager",
		"login_refused": "login", "http_403": "login", "http_500": "http_500",
	} {
		if got, _ := clientProblem(code); !strings.Contains(got, want) {
			t.Errorf("%s: %q lacks %q", code, got, want)
		}
	}
	qb := qbittest.New(t)
	d := directDeps(t, qb)
	setStored(t, d, func(s *models.Settings) { s.TorrentClients[0].Password = "no longer it" })
	watchClients(d)
	watchClients(d)
	wantNotices(t, d, "a login that stopped working", "Yata can\u2019t read qBittorrent*")
}

// What is out is remembered over a restart, so the notice isn't repeated and
// the client coming back is still said. Switched off, or with the client
// removed, there is nothing left to say.
func TestClientDownOutlivesARestart(t *testing.T) {
	d := testDeps(t)
	answer := quiWith(t, d)
	*answer = "502"
	watchClients(d)
	watchClients(d)
	restart := func() {
		cfg, err := config.Open(d.Cfg.Path())
		if err != nil {
			t.Fatal(err)
		}
		d.Cfg, d.clientsMissed = cfg, nil
	}
	restart()
	watchClients(d)
	watchClients(d)
	wantNotices(t, d, "still down after a restart", "Yata can\u2019t read qui*")
	restart()
	*answer = `[]`
	watchClients(d)
	wantNotices(t, d, "back after a restart", "Yata can\u2019t read qui", "qui is back*")

	*answer = "502"
	watchClients(d)
	watchClients(d)
	set := func(body string) {
		t.Helper()
		if code := sendJSON(t, NewRouter(d), http.MethodPatch, "/api/notifications", body); code != http.StatusOK {
			t.Fatalf("%s: status %d", body, code)
		}
	}
	set(`{"client_down":{"enabled":false}}`)
	before := noticesOf(t, d)
	for range 3 {
		watchClients(d)
	}
	*answer = `[]`
	watchClients(d)
	wantNotices(t, d, "switched off", before...)
	if got := d.Cfg.Notifications().ClientDown.Down; len(got) != 0 {
		t.Errorf("switched off, it still holds %v as down", got)
	}
}

func TestClientDownGoesWhereItIsSent(t *testing.T) {
	got := make(chan string, 10)
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		got <- fmt.Sprint(m["title"], " | ", m["message"])
	}))
	t.Cleanup(hook.Close)
	d := testDeps(t)
	answer := quiWith(t, d)
	patch := func(body string) {
		t.Helper()
		if code := sendJSON(t, NewRouter(d), http.MethodPatch, "/api/notifications", body); code != http.StatusOK {
			t.Fatalf("%s: status %d", body, code)
		}
	}
	patch(`{"upsert_destinations":[{"id":"hook","name":"Hook","type":"generic","url":"` + hook.URL + `","enabled":true}]}`)
	turn := func(a string) {
		*answer = a
		watchClients(d)
		watchClients(d)
	}
	turn("502")
	wantNotices(t, d, "by default", "Yata can\u2019t read qui*")

	patch(`{"client_down":{"destinations":["hook"]}}`)
	turn(`[]`)
	select {
	case m := <-got:
		if m != "Yata alert: qui is back | Yata can read it again." {
			t.Errorf("the webhook got %q", m)
		}
	case <-time.After(5 * time.Second):
		t.Error("nothing reached the webhook")
	}
	wantNotices(t, d, "sent to the webhook alone", "Yata can\u2019t read qui*")

	patch(`{"delete_destinations":["hook"]}`)
	turn("502")
	if n := len(noticesOf(t, d)); n != 2 {
		t.Errorf("with its only destination deleted, %d notices in the centre, want 2", n)
	}
	select {
	case m := <-got:
		t.Errorf("the webhook got %q besides", m)
	default:
	}
}

// An alerts file says nothing of this notice, and a page can't set what the
// server keeps.
func TestClientDownSettingSurvivesAnImport(t *testing.T) {
	d := testDeps(t)
	router := NewRouter(d)
	on := func() models.ClientDownConfig { return d.Cfg.Notifications().ClientDown }
	if c := on(); c.Enabled == nil || !*c.Enabled || !reflect.DeepEqual(c.Destinations, []string{"in-app"}) {
		t.Fatalf("a fresh install has %+v", c)
	}
	if err := d.Cfg.UpdateClientDown([]string{"deluge"}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ method, body string }{
		{http.MethodPatch, `{"client_down":{"enabled":false,"destinations":[]}}`},
		{http.MethodPut, `{"destinations":[],"rules":[]}`},
		{http.MethodPatch, `{"digest":{"hour":7}}`},
		{http.MethodPut, `{"destinations":[],"rules":[],"client_down":{"enabled":false,"destinations":[],"down":["qui"]}}`},
	} {
		if code := sendJSON(t, router, c.method, "/api/notifications", c.body); code != http.StatusOK {
			t.Fatalf("%s: status %d", c.body, code)
		}
		if got := on(); *got.Enabled || len(got.Destinations) != 0 || !slices.Equal(got.Down, []string{"deluge"}) {
			t.Errorf("after %s %s: on %v, %+v", c.method, c.body, *got.Enabled, got)
		}
	}
}
