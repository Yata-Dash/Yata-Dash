package config

import (
	"regexp"
	"slices"
	"strconv"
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
	// This address was filled in from the start, so that alone was no qui.
	const filledIn = "http://localhost:7476"
	quiURL := strings.TrimRight(strings.TrimSpace(old.QUIURL), "/")
	if quiURL != "" && (quiURL != filledIn || old.QUIAPIKey != "" || len(old.QUIEnabledInstances) > 0) {
		c := models.TorrentClient{ID: "qui", Kind: models.ClientQUI, URL: quiURL, Password: old.QUIAPIKey,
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
	// A backup whose client was removed counts with the others from then on.
	for i, c := range kept {
		if !CanBackUp(kept, c, c.BackupFor) {
			kept[i].BackupFor = ""
		}
	}
	s.TorrentClients = kept
}

// CanBackUp reports whether c can stand in for source, a client or an instance
// of a qui (see models.TorrentClient.BackupFor). It has to be one Yata reads
// directly, of the same software, and neither can be part of another such pair.
func CanBackUp(clients []models.TorrentClient, c models.TorrentClient, source string) bool {
	id, instance, ofQUI := strings.Cut(source, "/")
	i := slices.IndexFunc(clients, func(o models.TorrentClient) bool { return o.ID == id })
	if i < 0 || id == c.ID || c.Kind == models.ClientQUI {
		return false
	}
	for _, o := range clients {
		if o.ID != c.ID && (o.BackupFor == source || o.BackupFor == c.ID) {
			return false
		}
	}
	target := clients[i]
	if n, err := strconv.Atoi(instance); ofQUI && (err != nil || n < 1 || strconv.Itoa(n) != instance) {
		return false
	}
	return target.BackupFor == "" && ofQUI == (target.Kind == models.ClientQUI) &&
		(target.Kind == models.ClientDeluge) == (c.Kind == models.ClientDeluge)
}

func copyClients(in []models.TorrentClient) []models.TorrentClient {
	out := slices.Clone(in)
	for i := range out {
		out[i].Instances = slices.Clone(out[i].Instances)
	}
	return out
}
