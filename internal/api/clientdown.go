package api

import (
	"encoding/json"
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
	for _, s := range states {
		told := slices.Contains(conf.Down, s.id)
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
					sendClientNotice(d, conf, s.id, title, s.problem)
				})
				told = true
			}
		}
		if told {
			down = append(down, s.id)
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

// clientStates asks each torrent client that is set up whether it can be read.
func clientStates(d *Deps, set models.Settings) []clientState {
	var out []clientState
	// Its address is filled in from the start, so that alone says nothing.
	if set.QUIURL != "" && (set.QUIAPIKey != "" || len(set.QUIEnabledInstances) > 0) {
		out = quiStates(set)
	}
	for _, k := range directKinds {
		client := d.direct.client(k, set)
		if client == nil {
			continue
		}
		s := clientState{id: k.id, name: k.name}
		if _, err := client.Bar(); err != nil {
			s.problem, s.refused = clientProblem(torrentclient.Code(err))
		}
		out = append(out, s)
	}
	return out
}

func quiStates(set models.Settings) []clientState {
	qui := clientState{id: "qui", name: "qui"}
	var instances []struct {
		ID        int    `json:"id"`
		Name      string `json:"name"`
		Connected bool   `json:"connected"`
		Active    *bool  `json:"isActive"` // false: switched off in qui
	}
	body, _, err := quiFetch(strings.TrimRight(set.QUIURL, "/")+"/api/instances", set.QUIAPIKey)
	if err != nil {
		qui.problem, qui.refused = clientProblem(err.Error())
	} else if json.Unmarshal(body, &instances) != nil {
		qui.problem, qui.refused = clientProblem("bad_reply")
	}
	out := []clientState{qui}
	for _, id := range set.QUIEnabledInstances {
		s := clientState{id: quiSourceID(id), unknown: qui.problem != ""}
		for _, in := range instances {
			if in.ID != id {
				continue
			}
			s.name = in.Name + " (in qui)"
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
