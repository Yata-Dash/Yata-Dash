package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/go-chi/chi/v5"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/netguard"
	"github.com/Yata-Dash/Yata-Dash/internal/qbittorrent"
)

// A qBittorrent read directly, for those who don't run qui: its bar on the
// dashboard, and connecting to it. Its torrents join the pass in quiseed.go.

func registerQBittorrent(r chi.Router, d *Deps) {
	// It contacts an address the caller names, with a stored password when
	// that is the stored address: a POST, for the cross-site check.
	r.Post("/qbittorrent/connect", connectQBittorrent(d))
	r.With(sameSiteOnly(d)).Get("/qbittorrent/stats", qbittorrentStats(d))
}

// qbittorrentHolder keeps the client of the stored connection, and with it the
// session and whether the login was turned down (see qbittorrent.Client).
type qbittorrentHolder struct {
	mu   sync.Mutex
	held *qbittorrent.Client
}

// client returns the client for the stored connection, nil when there is none.
func (h *qbittorrentHolder) client(set models.Settings) *qbittorrent.Client {
	conf := qbittorrentConf(set)
	if conf.URL == "" {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.held == nil || h.held.Config() != conf {
		h.held = qbittorrent.New(conf)
	}
	return h.held
}

// keep makes c, which has just worked, the one in use.
func (h *qbittorrentHolder) keep(c *qbittorrent.Client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.held = c
}

func qbittorrentConf(s models.Settings) qbittorrent.Config {
	return qbittorrent.Config{URL: s.QBittorrentURL, Username: s.QBittorrentUsername, Password: s.QBittorrentPassword}
}

// POST /api/qbittorrent/connect {url, username, password} → {version}
//
// Logs in once, and saves the three together if that worked. They are never
// saved as they are typed, unlike the other settings: each wrong login counts
// towards qBittorrent blocking Yata's address.
func connectQBittorrent(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			URL      string `json:"url"`
			Username string `json:"username"`
			Password string `json:"password"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
			jsonError(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		target, err := qbittorrentAddress(req.URL)
		if err != nil {
			jsonError(w, err.Error(), http.StatusBadRequest)
			return
		}
		conf := qbittorrent.Config{URL: target, Username: strings.TrimSpace(req.Username), Password: req.Password}
		if conf.Password == maskedKey {
			// Security: the stored password only goes to the stored address.
			set := d.Cfg.Settings()
			if set.QBittorrentURL == "" || !storedSecretFollows(set.QBittorrentURL, target) {
				jsonError(w, "password_needed", http.StatusBadRequest)
				return
			}
			conf.Password = set.QBittorrentPassword
		}
		auditPrivateDestination(d, "qbittorrent", target)

		client := qbittorrent.New(conf)
		version, err := client.Version()
		if err != nil {
			d.logWarnf("qbittorrent: could not connect: %v", err)
			// Not the status it gave: a 401 of its own means the Yata login.
			jsonError(w, qbittorrent.Code(err), http.StatusBadGateway)
			return
		}
		before, _, err := d.Cfg.PatchSettings(func(s *models.Settings) error {
			s.QBittorrentURL, s.QBittorrentUsername, s.QBittorrentPassword = conf.URL, conf.Username, conf.Password
			return nil
		})
		if err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		d.qbit.keep(client)
		d.logInfof("qbittorrent: connected (%s)", version)
		startSettle(d, quiConfOf(before)) // also when nothing changed: it may not have been read for a while
		jsonOK(w, map[string]any{"version": version})
	}
}

// qbittorrentAddress tidies a typed or pasted Web UI address: http:// when
// there is no scheme, and none of what a page adds after it.
func qbittorrentAddress(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("url is required")
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := netguard.Validate(raw, qbittorrent.Policy)
	if err != nil {
		return "", err
	}
	clean := url.URL{Scheme: u.Scheme, Host: u.Host, Path: strings.TrimRight(u.Path, "/")}
	return clean.String(), nil
}

// GET /api/qbittorrent/stats — the bar's numbers, named as /api/qui/stats
// names an instance's.
func qbittorrentStats(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		set := d.Cfg.Settings()
		client := d.qbit.client(set)
		if client == nil {
			jsonOK(w, map[string]any{"error": "not_connected"})
			return
		}
		bar, err := client.Bar()
		if err != nil {
			jsonOK(w, map[string]any{"error": qbittorrent.Code(err)})
			return
		}
		out := map[string]any{
			"connection_status":    bar.Connection,
			"dl_info_speed":        bar.DownloadSpeed,
			"up_info_speed":        bar.UploadSpeed,
			"dl_rate_limit":        bar.DownloadLimit,
			"up_rate_limit":        bar.UploadLimit,
			"use_alt_speed_limits": bar.AltLimits,
			"free_space_on_disk":   bar.FreeSpace,
			"global_ratio":         bar.Ratio,
			"seeding":              bar.Seeding,
			"downloading":          bar.Downloading,
			"paused":               bar.Paused,
			"errors":               bar.Errored,
			"checking":             bar.Checking,
			"total_torrents":       bar.Total,
			"total_size":           bar.Size,
			"unregistered":         nil,
			"need_seeding":         nil,
		}
		// Both come from the last refresh, and only while the counts are on.
		if n, ok := d.quiNeeds.get(qbittorrentSourceID); ok && set.QUIAlertsEnabled {
			out["need_seeding"] = n
			if n.unregistered != nil {
				out["unregistered"] = *n.unregistered
			}
		}
		jsonOK(w, out)
	}
}
