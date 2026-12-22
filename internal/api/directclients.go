package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/go-chi/chi/v5"

	"github.com/Yata-Dash/Yata-Dash/internal/deluge"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/netguard"
	"github.com/Yata-Dash/Yata-Dash/internal/qbittorrent"
	"github.com/Yata-Dash/Yata-Dash/internal/torrentclient"
)

// The torrent clients Yata reads directly, for those who don't run qui: their
// bars on the dashboard, and connecting to them. Their torrents join the pass
// in quiseed.go.

// directKind is one such client. The user can connect one of each.
type directKind struct {
	id   string // in its paths, the log and torrentSource ids
	name string
	conf func(models.Settings) torrentclient.Config
	save func(*models.Settings, torrentclient.Config)
	dial func(torrentclient.Config) torrentclient.Client
}

var directKinds = [...]directKind{
	{
		id: "qbittorrent", name: "qBittorrent",
		conf: func(s models.Settings) torrentclient.Config {
			return torrentclient.Config{URL: s.QBittorrentURL, Username: s.QBittorrentUsername, Password: s.QBittorrentPassword}
		},
		save: func(s *models.Settings, c torrentclient.Config) {
			s.QBittorrentURL, s.QBittorrentUsername, s.QBittorrentPassword = c.URL, c.Username, c.Password
		},
		dial: func(c torrentclient.Config) torrentclient.Client { return qbittorrent.New(c) },
	},
	{
		id: "deluge", name: "Deluge",
		conf: func(s models.Settings) torrentclient.Config {
			return torrentclient.Config{URL: s.DelugeURL, Password: s.DelugePassword}
		},
		save: func(s *models.Settings, c torrentclient.Config) { s.DelugeURL, s.DelugePassword = c.URL, c.Password },
		dial: func(c torrentclient.Config) torrentclient.Client { return deluge.New(c) },
	},
}

// directConfs is how each of them is reached; those not connected have no URL.
type directConfs [len(directKinds)]torrentclient.Config

func directConfsOf(s models.Settings) (out directConfs) {
	for i, k := range directKinds {
		out[i] = k.conf(s)
	}
	return out
}

func registerDirectClients(r chi.Router, d *Deps) {
	for _, k := range directKinds {
		// It contacts an address the caller names, with a stored password when
		// that is the stored address: a POST, for the cross-site check.
		r.Post("/"+k.id+"/connect", connectDirect(d, k))
		r.With(sameSiteOnly(d)).Get("/"+k.id+"/stats", directStats(d, k))
	}
}

// directHolder keeps the client of each stored connection, and with it the
// session and whether the login was turned down.
type directHolder struct {
	mu   sync.Mutex
	held map[string]heldClient // by directKind id
}

type heldClient struct {
	conf   torrentclient.Config
	client torrentclient.Client
}

// client returns the client for the stored connection, nil when there is none.
func (h *directHolder) client(k directKind, set models.Settings) torrentclient.Client {
	conf := k.conf(set)
	if conf.URL == "" {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if have := h.held[k.id]; have.client != nil && have.conf == conf {
		return have.client
	}
	return h.set(k, conf, k.dial(conf))
}

// keep makes c, which has just worked, the one in use.
func (h *directHolder) keep(k directKind, conf torrentclient.Config, c torrentclient.Client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.set(k, conf, c)
}

func (h *directHolder) set(k directKind, conf torrentclient.Config, c torrentclient.Client) torrentclient.Client {
	if h.held == nil {
		h.held = map[string]heldClient{}
	}
	h.held[k.id] = heldClient{conf, c}
	return c
}

// POST /api/<client>/connect {url, username, password} → {version}
//
// Logs in once, and saves them together if that worked. They are never saved
// as they are typed, unlike the other settings: a few wrong logins make
// qBittorrent block Yata's address.
func connectDirect(d *Deps, k directKind) http.HandlerFunc {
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
		target, err := directAddress(req.URL)
		if err != nil {
			jsonError(w, err.Error(), http.StatusBadRequest)
			return
		}
		conf := torrentclient.Config{URL: target, Username: strings.TrimSpace(req.Username), Password: req.Password}
		if conf.Password == maskedKey {
			// Security: the stored password only goes to the stored address.
			stored := k.conf(d.Cfg.Settings())
			if stored.URL == "" || !storedSecretFollows(stored.URL, target) {
				jsonError(w, "password_needed", http.StatusBadRequest)
				return
			}
			conf.Password = stored.Password
		}
		auditPrivateDestination(d, k.id, target)

		client := k.dial(conf)
		version, err := client.Version()
		if err != nil {
			d.logWarnf("%s: could not connect: %v", k.id, err)
			// Not the status it gave: a 401 of its own means the Yata login.
			jsonError(w, torrentclient.Code(err), http.StatusBadGateway)
			return
		}
		before, stored, err := d.Cfg.PatchSettings(func(s *models.Settings) error {
			k.save(s, conf)
			return nil
		})
		if err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		d.direct.keep(k, k.conf(stored), client)
		d.logInfof("%s: connected (%s)", k.id, version)
		startSettle(d, quiConfOf(before)) // also when nothing changed: it may not have been read for a while
		jsonOK(w, map[string]any{"version": version})
	}
}

// directAddress tidies a typed or pasted Web UI address: http:// when
// there is no scheme, and none of what a page adds after it.
func directAddress(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("url is required")
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := netguard.Validate(raw, torrentclient.Policy)
	if err != nil {
		return "", err
	}
	clean := url.URL{Scheme: u.Scheme, Host: u.Host, Path: strings.TrimRight(u.Path, "/")}
	return clean.String(), nil
}

// GET /api/<client>/stats — the bar's numbers, named as /api/qui/stats
// names an instance's.
func directStats(d *Deps, k directKind) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		set := d.Cfg.Settings()
		client := d.direct.client(k, set)
		if client == nil {
			jsonOK(w, map[string]any{"error": "not_connected"})
			return
		}
		bar, err := client.Bar()
		if err != nil {
			jsonOK(w, map[string]any{"error": torrentclient.Code(err)})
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
			"queued":               bar.Queued,
			"total_torrents":       bar.Total,
			"total_size":           bar.Size,
			"unregistered":         nil,
			"need_seeding":         nil,
		}
		// Both come from the last refresh, and only while the counts are on.
		if n, ok := d.quiNeeds.get(k.id); ok && set.QUIAlertsEnabled {
			out["need_seeding"] = n
			if n.unregistered != nil {
				out["unregistered"] = *n.unregistered
			}
		}
		jsonOK(w, out)
	}
}
