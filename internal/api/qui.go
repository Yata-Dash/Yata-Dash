package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/netguard"
	"github.com/Yata-Dash/Yata-Dash/internal/torrentclient"
)

// qui manages qBittorrents (github.com/autobrr/qui), which it calls instances.
// Yata reads each on its own.

// quiPolicy: qui is a companion app, normally on localhost or the LAN, so
// private destinations have to be allowed. Redirects are pinned to the
// configured origin — a qui instance has no reason to bounce Yata elsewhere,
// and without the pin an attacker-controlled host could answer 302 to
// somewhere internal and the LAN allowance would let it through.
var quiPolicy = netguard.Policy{AllowPrivate: true, PinOrigin: true}

var quiClient = netguard.Client(10*time.Second, quiPolicy)

const (
	// errNotQUI: something else answers at the address.
	errNotQUI torrentclient.Error = "not_qui"
	// errNoKey: qui wants an API key and has been given none.
	errNoKey torrentclient.Error = "login_needed"
)

// quiInstance is one qBittorrent a qui manages.
type quiInstance struct {
	ID        int    `json:"id"`
	Name      string `json:"name"`
	Host      string `json:"host"`
	Connected bool   `json:"connected"`
	Active    *bool  `json:"isActive,omitempty"` // false: switched off in qui
}

// quiInstances lists a qui's instances.
func quiInstances(base, key string) ([]quiInstance, error) {
	body, status, err := quiFetch(base+"/api/instances", key)
	if status == http.StatusNotFound {
		return nil, errNotQUI
	}
	if err != nil {
		return nil, err
	}
	var list []json.RawMessage
	if json.Unmarshal(body, &list) != nil {
		return nil, errNotQUI
	}
	out := []quiInstance{}
	for _, raw := range list {
		// The id goes into the page and into paths: only a whole number does,
		// and none JavaScript would round.
		var in quiInstance
		if json.Unmarshal(raw, &in) == nil && in.ID > 0 && in.ID < 1<<53 {
			out = append(out, in)
		}
	}
	return out, nil
}

// quiBar returns the numbers for one instance's bar.
func quiBar(c models.TorrentClient, instance int) (map[string]any, error) {
	body, _, err := quiFetch(fmt.Sprintf("%s/api/instances/%d/torrents?page=1&limit=1", c.URL, instance), c.Password)
	if err != nil {
		return nil, err
	}
	var data struct {
		Server map[string]any `json:"serverState"`
		Stats  map[string]any `json:"stats"`
		Counts struct {
			Status map[string]any `json:"status"`
		} `json:"counts"`
	}
	if json.Unmarshal(body, &data) != nil {
		return nil, torrentclient.ErrReply
	}
	ss, ts := data.Server, data.Stats
	return map[string]any{
		"connection_status":    ss["connection_status"],
		"dl_info_speed":        ss["dl_info_speed"],
		"up_info_speed":        ss["up_info_speed"],
		"dl_rate_limit":        ss["dl_rate_limit"],
		"up_rate_limit":        ss["up_rate_limit"],
		"use_alt_speed_limits": ss["use_alt_speed_limits"],
		"free_space_on_disk":   ss["free_space_on_disk"],
		"global_ratio":         ss["global_ratio"],
		"seeding":              ts["seeding"],
		"downloading":          ts["downloading"],
		"paused":               ts["paused"],
		"errors":               ts["error"],
		"checking":             ts["checking"],
		"total_torrents":       ts["total"],
		"total_size":           ts["totalSize"],
		// Not in an older qui's answer: null, and the bar leaves it out.
		"unregistered": data.Counts.Status["unregistered"],
		"need_seeding": nil,
	}, nil
}

// quiFetch reads one path of a qui. The status is 0 when it gave none, or an
// answer that couldn't be read.
func quiFetch(url, apiKey string) (body []byte, status int, err error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/json")
	if apiKey != "" {
		req.Header.Set("X-API-Key", apiKey)
	}
	resp, err := quiClient.Do(req)
	if err != nil {
		return nil, 0, torrentclient.ErrUnreachable
	}
	defer resp.Body.Close()
	if refused := resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden; refused && apiKey == "" {
		return nil, resp.StatusCode, errNoKey
	}
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, torrentclient.StatusError(resp.StatusCode)
	}
	if body, err = netguard.ReadLimited(resp.Body, netguard.MaxResponseBytes); err != nil {
		return nil, 0, torrentclient.ErrReply
	}
	return body, http.StatusOK, nil
}
