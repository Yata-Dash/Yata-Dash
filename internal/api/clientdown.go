package api

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/notify"
	"github.com/Yata-Dash/Yata-Dash/internal/store"
	"github.com/Yata-Dash/Yata-Dash/internal/torrentclient"
)

// The notice that a torrent client stopped answering, and the one that it is
// back. Not an alert rule: those are about trackers. Asked once per refresh
// cycle, whether or not the torrent stats are on.

// clientDownAfter is how many refreshes in a row a client must miss: one is
// what a restart or an update of it takes.
const clientDownAfter = 2

// clientState is what one torrent client answered.
type clientState struct {
	id, name string
	// problem is why it can't be read, "" when it can.
	problem string
	refused bool // it does answer, but not with what Yata needs
	unknown bool // it can't be told: qui, which would know, doesn't answer
	// backups are those of one that can't be read, which are read in its place.
	backups []clientState
}

// inItsPlace says what Yata reads while a client can't be read, "" without a
// backup.
func (s clientState) inItsPlace() string {
	var read, unread []string
	for _, b := range s.backups {
		if b.problem == "" {
			read = append(read, b.name)
		} else {
			unread = append(unread, b.name)
		}
	}
	out := ""
	if len(read) > 0 {
		out = " Yata reads " + strings.Join(read, " and ") + " in its place."
	}
	if len(unread) > 0 {
		out += " " + strings.Join(unread, " and ") + " can\u2019t be read in its place either."
	}
	return out
}

// watchClients asks every torrent client that is set up, and sends a notice
// for each that has now missed too many refreshes, or is back after one. Only
// the refresh loop calls it.
func watchClients(d *Deps) {
	conf := d.Cfg.Notifications().ClientDown
	var states []clientState
	if conf.Enabled != nil && *conf.Enabled {
		states = clientStates(d, d.Cfg.Settings())
	}
	missed := map[string]int{}
	var down []string // the clients a notice is out for, from now on
	var notices []func()
	said := map[string]bool{} // backups that a client's notice says can't be read
	watch := func(s clientState) {
		told := slices.Contains(conf.Down, s.id) || said[s.id]
		switch {
		case s.unknown:
			missed[s.id] = d.clientsMissed[s.id]
		case s.problem == "":
			if told {
				notices = append(notices, func() {
					sendClientNotice(d, conf, s.id, s.name+" is back", "Yata can read it again.")
				})
				told = false
			}
		default:
			missed[s.id] = d.clientsMissed[s.id] + 1
			d.logDebugf("clients: %s missed %d refresh(es): %s", s.name, missed[s.id], s.problem)
			if !told && missed[s.id] >= clientDownAfter {
				title := s.name + " is down"
				if s.refused {
					title = "Yata can\u2019t read " + s.name
				}
				notices = append(notices, func() {
					sendClientNotice(d, conf, s.id, title, s.problem+s.inItsPlace())
				})
				told = true
				for _, b := range s.backups {
					said[b.id] = b.problem != ""
				}
			}
		}
		if told {
			down = append(down, s.id)
		}
	}
	for _, s := range states {
		watch(s)
		for _, b := range s.backups {
			watch(b)
		}
	}
	d.clientsMissed = missed
	if !slices.Equal(down, conf.Down) {
		// Before sending: a notice that can't be remembered would go out again
		// at every refresh.
		if err := d.Cfg.UpdateClientDown(down); err != nil {
			d.logWarnf("clients: could not store which are down, so no notice is sent: %v", err)
			return
		}
	}
	for _, send := range notices {
		send()
	}
}

// clientStates asks each torrent client that is switched on whether it can be
// read, and a backup only when the one it is for can't.
func clientStates(d *Deps, set models.Settings) []clientState {
	ask := func(c models.TorrentClient) clientState {
		s := clientState{id: c.ID, name: c.Name}
		if _, err := d.direct.client(c).Bar(); err != nil {
			s.problem, s.refused = clientProblem(torrentclient.Code(err))
		}
		return s
	}
	var out []clientState
	clients, backups := clientRoles(set)
	for _, c := range clients {
		states := []clientState{}
		if c.Kind == models.ClientQUI {
			states = quiStates(c)
		} else {
			states = append(states, ask(c))
		}
		for i, s := range states {
			sources := []string{s.id}
			if c.Kind == models.ClientQUI && i == 0 {
				sources = sourcesOf(c) // qui itself: none of them can be read
			}
			for _, id := range sources {
				if b, ok := backups[id]; ok && s.problem != "" {
					states[i].backups = append(states[i].backups, ask(b))
				}
			}
		}
		out = append(out, states...)
	}
	return out
}

// quiStates are those of a qui and of each of its instances that is read.
func quiStates(c models.TorrentClient) []clientState {
	qui := clientState{id: c.ID, name: c.Name}
	instances, err := quiInstances(c.URL, c.Password)
	if err != nil {
		qui.problem, qui.refused = clientProblem(torrentclient.Code(err))
	}
	out := []clientState{qui}
	for _, id := range c.Instances {
		s := clientState{id: instanceSource(c.ID, id), unknown: qui.problem != ""}
		for _, in := range instances {
			if in.ID != id {
				continue
			}
			s.name = fmt.Sprintf("%s (in %s)", in.Name, c.Name)
			if !in.Connected {
				s.problem = "qui can\u2019t connect to it. Is qBittorrent running?"
			}
			if in.Active != nil && !*in.Active {
				s.name = "" // nobody expects it to answer
			}
		}
		if s.unknown || s.name != "" {
			out = append(out, s)
		}
	}
	return out
}

// clientProblem puts an error code into words. refused: the client is there.
func clientProblem(code string) (text string, refused bool) {
	switch code {
	case "connection_error":
		return "Nothing answers at its address. Is it running?", false
	case "daemon_offline":
		return "Its Web UI answers, but the daemon behind it doesn\u2019t. Is deluged running?", false
	case "daemon_not_chosen":
		return "Its Web UI isn\u2019t connected to a daemon. Choose one in its Connection Manager.", true
	case "address_refused":
		return "It refuses the address Yata uses. Add that to \u201cServer domains\u201d in its Web UI options.", true
	case "proxy_login":
		return "Something in front of it, such as a reverse proxy, asks for a login of its own.", true
	case "login_refused", "login_blocked", "login_needed", "key_refused", "http_401", "http_403":
		return "It turns Yata\u2019s login down. Connect it again in Settings → Integrations.", true
	}
	return fmt.Sprintf("Its answer isn\u2019t one Yata can use (%s).", code), true
}

// sendClientNotice sends one notice to the chosen destinations. Where none of
// them is left, it goes to the notification centre rather than nowhere.
func sendClientNotice(d *Deps, conf models.ClientDownConfig, id, title, body string) {
	d.logInfof("clients: %s. %s", title, body)
	all := d.Cfg.Notifications()
	dests := notify.ResolveDestinations(all, conf.Destinations)
	if len(dests) == 0 {
		dests = notify.ResolveDestinations(all, []string{models.InAppDestinationID})
	}
	inApp, webhooks := notify.SplitDestinations(dests)
	if inApp && d.DB != nil {
		// The last word is the one that counts: an unread notice from before
		// gives way, where the store would keep it and drop this one.
		rule := "torrent_client:" + id
		if last, ok := d.DB.LatestAlert(rule); ok && last.ReadAt == 0 {
			_ = d.DB.MarkAlertsRead([]int64{last.ID}, time.Now().UTC())
		}
		if err := d.DB.AddAlert(store.Alert{At: time.Now().UTC().Unix(), RuleID: rule, RuleName: "Torrent client", Title: title, Body: body}); err != nil {
			d.logWarnf("clients: recording the notice failed: %v", err)
		}
	}
	for _, dest := range webhooks {
		go func() {
			if err := notify.Send(dest, "Yata alert: "+title, body); err != nil {
				d.logWarnf("clients: notice to %s failed: %v", dest.Name, err)
			}
		}()
	}
}
