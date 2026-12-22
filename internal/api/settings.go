package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/Yata-Dash/Yata-Dash/internal/config"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

func registerSettings(r chi.Router, d *Deps) {
	r.Get("/settings", getSettings(d))
	r.Put("/settings", putSettings(d))
	r.Patch("/settings", patchSettings(d))
}

// getSettings returns the settings with secrets masked. The QUI API key is
// never sent to the browser — clients see the mask sentinel when a key is
// stored and send it back unchanged to mean "keep the existing key".
func getSettings(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		jsonOK(w, maskSettings(d.Cfg.Settings()))
	}
}

func maskSettings(s models.Settings) models.Settings {
	if s.QUIAPIKey != "" {
		s.QUIAPIKey = maskedKey
	}
	if s.ProwlarrAPIKey != "" {
		s.ProwlarrAPIKey = maskedKey
	}
	if s.JackettAdminPassword != "" {
		s.JackettAdminPassword = maskedKey
	}
	if s.QBittorrentPassword != "" {
		s.QBittorrentPassword = maskedKey
	}
	if s.DelugePassword != "" {
		s.DelugePassword = maskedKey
	}
	return s
}

// putSettings refuses the old full-object write. A page that loaded settings
// earlier would send every field back at the value it loaded, undoing changes
// made since in another tab or by a restart with an edited config (#94). A
// page still running the old script gets this and is told to reload.
func putSettings(_ *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		jsonError(w, "settings_reload_required: this page is out of date, reload it to save settings", http.StatusConflict)
	}
}

// errSettingsOriginMoved refuses a typed key meant for a service address that
// has since been changed to another origin elsewhere (see errOriginMoved).
var errSettingsOriginMoved = errors.New("an address on this page was changed elsewhere since it was loaded; nothing was saved — reload the page and enter the key again")

// takeExpectedURLs removes the optional "expected" object from a settings
// patch: the service addresses the page showed, by setting name ("qui_url"),
// checked against a typed key but never stored. Returns the body without it.
func takeExpectedURLs(present map[string]json.RawMessage, body []byte) (map[string]string, []byte, error) {
	raw, ok := present["expected"]
	if !ok {
		return nil, body, nil
	}
	var expected map[string]string
	if err := json.Unmarshal(raw, &expected); err != nil {
		return nil, nil, errors.New("expected must map setting names to addresses")
	}
	delete(present, "expected")
	body, err := json.Marshal(present)
	return expected, body, err
}

// hostEdits are a settings patch's optional allowed_hosts_add and
// allowed_hosts_remove: names to put on or take off the stored list. A page
// sending the whole list would undo a change made to it in another tab.
type hostEdits struct {
	Add    []string `json:"allowed_hosts_add"`
	Remove []string `json:"allowed_hosts_remove"`
}

// takeHostEdits removes the host edits from a settings patch, which names
// settings only. Returns the body without them.
func takeHostEdits(present map[string]json.RawMessage, body []byte) (hostEdits, []byte, error) {
	var e hostEdits
	_, add := present["allowed_hosts_add"]
	_, remove := present["allowed_hosts_remove"]
	if !add && !remove {
		return e, body, nil
	}
	if err := json.Unmarshal(body, &e); err != nil {
		return e, nil, errors.New("allowed_hosts_add and allowed_hosts_remove must be lists of hostnames")
	}
	delete(present, "allowed_hosts_add")
	delete(present, "allowed_hosts_remove")
	body, err := json.Marshal(present)
	return e, body, err
}

// apply returns hosts with the edits made, comparing names without case. A
// name already on the list isn't added again.
func (e hostEdits) apply(hosts []string) []string {
	key := func(h string) string { return strings.ToLower(strings.TrimSpace(h)) }
	gone, on := map[string]bool{}, map[string]bool{}
	for _, h := range e.Remove {
		gone[key(h)] = true
	}
	var out []string
	for _, h := range hosts {
		if !gone[key(h)] {
			out, on[key(h)] = append(out, h), true
		}
	}
	for _, h := range e.Add {
		if !on[key(h)] {
			out, on[key(h)] = append(out, h), true
		}
	}
	return out
}

// patchSettings changes only the settings named in the body; everything else
// keeps its current value, so two tabs editing different settings can't undo
// each other. Read, change and save happen under one lock (PatchSettings).
func patchSettings(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			jsonError(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		var present map[string]json.RawMessage
		if err := json.Unmarshal(body, &present); err != nil || present == nil {
			jsonError(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		expected, body, err := takeExpectedURLs(present, body)
		if err != nil {
			jsonError(w, err.Error(), http.StatusBadRequest)
			return
		}
		hosts, body, err := takeHostEdits(present, body)
		if err != nil {
			jsonError(w, err.Error(), http.StatusBadRequest)
			return
		}
		// null leaves a setting as it is, which is what leaving it out means: a
		// secret sent as null isn't one that was typed.
		for key, value := range present {
			if string(value) == "null" {
				delete(present, key)
			}
		}
		stored, ns, err := d.Cfg.PatchSettings(func(s *models.Settings) error {
			prev := *s
			dec := json.NewDecoder(bytes.NewReader(body))
			dec.DisallowUnknownFields()
			if err := dec.Decode(s); err != nil {
				return err
			}
			s.AllowedHosts = hosts.apply(s.AllowedHosts)
			// A typed secret belongs to the address the page showed: refused if
			// that service has since moved to another origin.
			for _, c := range []struct{ urlKey, secretKey, sent, oldURL string }{
				{"qui_url", "qui_api_key", s.QUIAPIKey, prev.QUIURL},
				{"prowlarr_url", "prowlarr_api_key", s.ProwlarrAPIKey, prev.ProwlarrURL},
				{"jackett_url", "jackett_admin_password", s.JackettAdminPassword, prev.JackettURL},
				{"qbittorrent_url", "qbittorrent_password", s.QBittorrentPassword, prev.QBittorrentURL},
				{"deluge_url", "deluge_password", s.DelugePassword, prev.DelugeURL},
			} {
				_, sent := present[c.secretKey]
				typed := sent && c.sent != maskedKey && strings.TrimSpace(c.sent) != ""
				if want, ok := expected[c.urlKey]; ok && typed && !storedSecretFollows(want, c.oldURL) {
					return errSettingsOriginMoved
				}
			}
			// A secret left out of the patch counts as the mask ("keep it"),
			// so moving one of these to another host still clears it.
			secret := func(key, sent, kept, newURL, oldURL string) string {
				if _, ok := present[key]; !ok {
					sent = maskedKey
				}
				return resolveMaskedSecret(sent, kept, newURL, oldURL)
			}
			s.QUIAPIKey = secret("qui_api_key", s.QUIAPIKey, prev.QUIAPIKey, s.QUIURL, prev.QUIURL)
			s.ProwlarrAPIKey = secret("prowlarr_api_key", s.ProwlarrAPIKey, prev.ProwlarrAPIKey, s.ProwlarrURL, prev.ProwlarrURL)
			s.JackettAdminPassword = secret("jackett_admin_password", s.JackettAdminPassword, prev.JackettAdminPassword, s.JackettURL, prev.JackettURL)
			s.QBittorrentPassword = secret("qbittorrent_password", s.QBittorrentPassword, prev.QBittorrentPassword, s.QBittorrentURL, prev.QBittorrentURL)
			s.DelugePassword = secret("deluge_password", s.DelugePassword, prev.DelugePassword, s.DelugeURL, prev.DelugeURL)
			return nil
		})
		if errors.Is(err, errSettingsOriginMoved) {
			// Not err: PatchSettings prefixes it as invalid settings.
			jsonError(w, errSettingsOriginMoved.Error(), http.StatusConflict)
			return
		}
		if errors.Is(err, config.ErrInvalidSettings) {
			jsonError(w, strings.TrimPrefix(err.Error(), config.ErrInvalidSettings.Error()+": "), http.StatusBadRequest)
			return
		}
		if err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		// Debug, not info — auto-save writes on every toggled setting.
		d.logDebugf("settings: saved")
		settleTorrentStats(d, stored, ns)
		jsonOK(w, maskSettings(ns))
	}
}

// settleTorrentStats runs after a settings save. When anything the torrent
// clients are read with changed, the qui layers are brought in line now rather
// than at the next refresh cycle. That fills a feature just switched on, and
// removes what one switched off (or a client removed) left behind; a pass
// already running drops its results and this runs after it.
// Async: a settings save must not wait on a round-trip to a client.
func settleTorrentStats(d *Deps, before, after models.Settings) {
	if from := quiConfOf(before); quiConfOf(after) != from {
		startSettle(d, from)
	}
}

func startSettle(d *Deps, from quiConf) {
	quiWork.Add(1)
	go func() {
		defer quiWork.Done()
		settleQUI(d, from)
	}()
}
