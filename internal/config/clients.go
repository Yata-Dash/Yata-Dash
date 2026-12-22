package config

import (
	"regexp"
	"slices"
	"strings"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

// clientNames are the kinds of torrent client there are, and what one is
// called until it is given a name.
var clientNames = map[string]string{
	models.ClientQUI:         "qui",
	models.ClientQBittorrent: "qBittorrent",
	models.ClientDeluge:      "Deluge",
}

// maxClientName keeps a client's name to what fits on its bar.
const maxClientName = 40

// clientID is what an id may look like: it goes into paths and the page.
var clientID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// convertOldClients moves the settings that held one client of each kind into
// TorrentClients, reporting whether there were any. Their ids are the kinds,
// which the notices already sent about them are filed under. Runs on load and
// import. Remove after 2027-07-08, six months after the release it is in.
func convertOldClients(s *models.Settings) bool {
	old := s.OldClientSettings
	s.OldClientSettings = models.OldClientSettings{}
	shown := func(bar *bool) bool { return bar == nil || *bar }
	add := func(c models.TorrentClient) {
		if !slices.ContainsFunc(s.TorrentClients, func(have models.TorrentClient) bool { return have.ID == c.ID }) {
			c.Name, c.Enabled = clientNames[c.Kind], true
			s.TorrentClients = append(s.TorrentClients, c)
		}
	}
	// Its address was filled in from the start, so that alone was no qui.
	if old.QUIURL != "" && (old.QUIAPIKey != "" || len(old.QUIEnabledInstances) > 0) {
		c := models.TorrentClient{ID: "qui", Kind: models.ClientQUI, URL: strings.TrimRight(strings.TrimSpace(old.QUIURL), "/"), Password: old.QUIAPIKey,
			Instances: old.QUIEnabledInstances, Bar: shown(old.QUIBarsVisible)}
		if len(c.Instances) == 0 {
			c.Instances, c.Bar = []int{1}, false // what was read when none was chosen, without a bar
		}
		add(c)
	}
	if old.QBittorrentURL != "" {
		add(models.TorrentClient{ID: "qbittorrent", Kind: models.ClientQBittorrent, URL: old.QBittorrentURL,
			Username: old.QBittorrentUsername, Password: old.QBittorrentPassword, Bar: shown(old.QBittorrentBarVisible)})
	}
	if old.DelugeURL != "" {
		add(models.TorrentClient{ID: "deluge", Kind: models.ClientDeluge, URL: old.DelugeURL,
			Password: old.DelugePassword, Bar: shown(old.DelugeBarVisible)})
	}
	return old.QUIURL != "" || old.QUIAPIKey != "" || old.QBittorrentURL != "" || old.DelugeURL != ""
}

// normalizeClients makes the list one the rest can rely on, whatever a file or
// an import held: a known kind, an address, a name, and an id of its own.
func normalizeClients(s *models.Settings) {
	kept := make([]models.TorrentClient, 0, len(s.TorrentClients))
	ids := map[string]bool{}
	for _, c := range s.TorrentClients {
		if clientNames[c.Kind] == "" || strings.TrimSpace(c.URL) == "" {
			continue
		}
		if !clientID.MatchString(c.ID) || ids[c.ID] {
			c.ID = newRuleID()
		}
		ids[c.ID] = true
		c.Name = strings.TrimSpace(c.Name)
		if runes := []rune(c.Name); len(runes) > maxClientName {
			c.Name = strings.TrimSpace(string(runes[:maxClientName]))
		}
		if c.Name == "" {
			c.Name = clientNames[c.Kind]
		}
		if c.Kind != models.ClientQUI || c.Instances == nil {
			c.Instances = []int{}
		}
		kept = append(kept, c)
	}
	s.TorrentClients = kept
}

func copyClients(in []models.TorrentClient) []models.TorrentClient {
	out := slices.Clone(in)
	for i := range out {
		out[i].Instances = slices.Clone(out[i].Instances)
	}
	return out
}
