package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/go-chi/chi/v5"

	"github.com/Yata-Dash/Yata-Dash/internal/config"
	"github.com/Yata-Dash/Yata-Dash/internal/deluge"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/netguard"
	"github.com/Yata-Dash/Yata-Dash/internal/qbittorrent"
	"github.com/Yata-Dash/Yata-Dash/internal/torrentclient"
)

// The torrent clients Yata reads (Settings → Integrations): adding, changing
// and removing them, and their bars on the dashboard. Their torrents are read
// by the pass in quiseed.go.

// clientKind is what the kinds of torrent client differ in.
type clientKind struct {
	id, name string
	// dial is nil for a qui, which is read one instance at a time (qui.go).
	dial func(torrentclient.Config) torrentclient.Client
}

var clientKinds = []clientKind{
	{models.ClientQUI, "qui", nil},
	{models.ClientQBittorrent, "qBittorrent", func(c torrentclient.Config) torrentclient.Client { return qbittorrent.New(c) }},
	{models.ClientDeluge, "Deluge", func(c torrentclient.Config) torrentclient.Client { return deluge.New(c) }},
}

func kindOf(id string) (clientKind, bool) {
	i := slices.IndexFunc(clientKinds, func(k clientKind) bool { return k.id == id })
	if i < 0 {
		return clientKind{}, false
	}
	return clientKinds[i], true
}

// connection is how a client is reached.
func connection(c models.TorrentClient) torrentclient.Config {
	return torrentclient.Config{URL: c.URL, Username: c.Username, Password: c.Password}
}

func clientByID(set models.Settings, id string) (models.TorrentClient, bool) {
	i := slices.IndexFunc(set.TorrentClients, func(c models.TorrentClient) bool { return c.ID == id })
	if i < 0 {
		return models.TorrentClient{}, false
	}
	return set.TorrentClients[i], true
}

func registerClients(r chi.Router, d *Deps) {
	// Both contact an address the caller names: a POST and a PATCH, which the
	// cross-site check covers.
	r.Post("/clients", addClient(d))
	r.Patch("/clients/{id}", changeClient(d))
	r.Delete("/clients/{id}", removeClient(d))
	// GETs, but they send a stored login: refused cross-site like the stats
	// refresh (see sameSiteOnly).
	r.With(sameSiteOnly(d)).Get("/clients/{id}/stats", clientStats(d))
	r.With(sameSiteOnly(d)).Get("/clients/{id}/instances", clientInstances(d))
	r.With(sameSiteOnly(d)).Get("/clients/{id}/same", clientSame(d))
}

// directHolder keeps the connection to each client read directly, and with it
// the session and whether the login was turned down.
type directHolder struct {
	mu   sync.Mutex
	held map[string]heldClient // by TorrentClient id
}

type heldClient struct {
	kind   string
	conf   torrentclient.Config
	client torrentclient.Client
}

// client returns the connection to a stored client, nil for a qui.
func (h *directHolder) client(c models.TorrentClient) torrentclient.Client {
	kind, ok := kindOf(c.Kind)
	if !ok || kind.dial == nil {
		return nil
	}
	conf := connection(c)
	h.mu.Lock()
	defer h.mu.Unlock()
	if have := h.held[c.ID]; have.client != nil && have.kind == c.Kind && have.conf == conf {
		return have.client
	}
	return h.set(c, kind.dial(conf))
}

// keep makes c, which has just worked, the one in use.
func (h *directHolder) keep(c models.TorrentClient, conn torrentclient.Client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.set(c, conn)
}

func (h *directHolder) set(c models.TorrentClient, conn torrentclient.Client) torrentclient.Client {
	if h.held == nil {
		h.held = map[string]heldClient{}
	}
	h.held[c.ID] = heldClient{c.Kind, connection(c), conn}
	return conn
}

// drop forgets a client that was removed or switched off. Switched on again, it
// logs in afresh.
func (h *directHolder) drop(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.held, id)
}

// clientRequest is a new client, or the changes to one: what isn't named stays.
type clientRequest struct {
	Kind      string  `json:"kind"`
	Name      *string `json:"name"`
	Enabled   *bool   `json:"enabled"`
	Bar       *bool   `json:"bar"`
	Instances *[]int  `json:"instances"`
	BackupFor *string `json:"backup_for"`
	// The connection. Naming the address logs in with it first, and nothing is
	// saved unless that worked.
	URL      *string `json:"url"`
	Username string  `json:"username"`
	Password string  `json:"password"`
}

func readClientRequest(w http.ResponseWriter, r *http.Request) (req clientRequest, ok bool) {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return req, false
	}
	if req.URL == nil && (req.Username != "" || req.Password != "") {
		// Which address they are for has to be said, or one tab's password
		// could go to the address another has just saved.
		jsonError(w, "a username or password needs the url it is for", http.StatusBadRequest)
		return req, false
	}
	return req, true
}

// connected is a connection that has just worked.
type connected struct {
	conf      torrentclient.Config
	client    torrentclient.Client // nil for a qui
	version   string               // "" for a qui, which doesn't say
	instances []int                // of a qui: all that are switched on
}

// connect logs in once with the connection a request names, answering the
// request itself when that didn't work. stored is the client it changes.
func connect(d *Deps, w http.ResponseWriter, kind clientKind, req clientRequest, stored models.TorrentClient) (got connected, ok bool) {
	target, err := clientAddress(*req.URL)
	if err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return got, false
	}
	got.conf = torrentclient.Config{URL: target, Username: strings.TrimSpace(req.Username), Password: req.Password}
	if got.conf.Password == maskedKey {
		// Security: the stored password only goes to the stored address.
		if stored.URL == "" || !storedSecretFollows(stored.URL, target) {
			jsonError(w, "password_needed", http.StatusBadRequest)
			return got, false
		}
		got.conf.Password = stored.Password
	}
	auditPrivateDestination(d, kind.id, target)
	if kind.dial == nil {
		got.conf.Username, got.conf.Password = "", strings.TrimSpace(got.conf.Password)
		var list []quiInstance
		if list, err = quiInstances(got.conf.URL, got.conf.Password); err == nil {
			for _, in := range list {
				if in.Active == nil || *in.Active {
					got.instances = append(got.instances, in.ID)
				}
			}
			if len(got.instances) == 0 {
				err = errEmptyQUI
			}
		}
	} else {
		got.client = kind.dial(got.conf)
		got.version, err = got.client.Version()
	}
	if err != nil {
		d.logWarnf("%s: could not connect: %v", kind.id, err)
		// Not the status it gave: a 401 of its own means the Yata login.
		jsonError(w, torrentclient.Code(err), http.StatusBadGateway)
		return got, false
	}
	return got, true
}

// apply puts what a request names on a client, one of clients or about to be.
// got is nil when it didn't connect.
func (req clientRequest) apply(clients []models.TorrentClient, c *models.TorrentClient, got *connected) error {
	if got != nil {
		before, _ := clientAddress(c.URL)
		moved := before != got.conf.URL
		c.URL, c.Username, c.Password = got.conf.URL, got.conf.Username, got.conf.Password
		if moved || len(c.Instances) == 0 {
			c.Instances = got.instances // another qui has its own
		}
	}
	if req.Instances != nil && c.Kind == models.ClientQUI {
		c.Instances = slices.Compact(slices.Sorted(slices.Values(*req.Instances)))
		if len(c.Instances) == 0 {
			return errNoInstances
		}
	}
	if req.Name != nil {
		c.Name = *req.Name
	}
	if req.Enabled != nil {
		c.Enabled = *req.Enabled
	}
	if req.Bar != nil {
		c.Bar = *req.Bar
	}
	if req.BackupFor != nil {
		if *req.BackupFor != "" && !config.CanBackUp(clients, *c, *req.BackupFor) {
			return errNoBackup
		}
		c.BackupFor = *req.BackupFor
	}
	return nil
}

// errEmptyQUI: a qui that has no qBittorrent to read yet.
const errEmptyQUI torrentclient.Error = "no_instances"

var (
	errNoClient    = errors.New("this torrent client was removed elsewhere; reload the page")
	errNoInstances = errors.New("choose at least one instance, or switch the client off")
	errNoBackup    = errors.New("this torrent client can't be the backup for that one")
)

// POST /api/clients {kind, url, username, password, …} → logs in once, and adds
// the client if that worked. It answers with the whole list, as PATCH and
// DELETE do.
func addClient(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, ok := readClientRequest(w, r)
		if !ok {
			return
		}
		kind, known := kindOf(req.Kind)
		if !known || req.URL == nil {
			jsonError(w, "kind and url are required", http.StatusBadRequest)
			return
		}
		got, ok := connect(d, w, kind, req, models.TorrentClient{})
		if !ok {
			return
		}
		c := models.TorrentClient{ID: newID(), Kind: kind.id, Enabled: true, Bar: true}
		saveClients(d, w, &got, c.ID, func(s *models.Settings) error {
			if err := req.apply(s.TorrentClients, &c, &got); err != nil {
				return err
			}
			if strings.TrimSpace(c.Name) == "" {
				c.Name = freeClientName(s.TorrentClients, kind.name)
			}
			s.TorrentClients = append(s.TorrentClients, c)
			return nil
		})
	}
}

// PATCH /api/clients/{id} changes what the body names.
func changeClient(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, ok := readClientRequest(w, r)
		if !ok {
			return
		}
		id := chi.URLParam(r, "id")
		stored, found := clientByID(d.Cfg.Settings(), id)
		if !found {
			jsonError(w, errNoClient.Error(), http.StatusNotFound)
			return
		}
		var got *connected
		if req.URL != nil {
			kind, _ := kindOf(stored.Kind)
			worked, ok := connect(d, w, kind, req, stored)
			if !ok {
				return
			}
			got = &worked
		}
		saveClients(d, w, got, id, func(s *models.Settings) error {
			i := slices.IndexFunc(s.TorrentClients, func(c models.TorrentClient) bool { return c.ID == id })
			if i < 0 || s.TorrentClients[i].Kind != stored.Kind {
				return errNoClient
			}
			return req.apply(s.TorrentClients, &s.TorrentClients[i], got)
		})
	}
}

// DELETE /api/clients/{id}. One that is gone already is no error.
func removeClient(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		saveClients(d, w, nil, id, func(s *models.Settings) error {
			s.TorrentClients = slices.DeleteFunc(s.TorrentClients, func(c models.TorrentClient) bool { return c.ID == id })
			return nil
		})
	}
}

// saveClients makes a change to the client id, and answers with the list. got
// is the connection it was made with, nil for none.
func saveClients(d *Deps, w http.ResponseWriter, got *connected, id string, change func(*models.Settings) error) {
	before, after, err := d.Cfg.PatchSettings(change)
	switch {
	case errors.Is(err, errNoClient):
		jsonError(w, errNoClient.Error(), http.StatusNotFound)
		return
	case errors.Is(err, config.ErrInvalidSettings):
		jsonError(w, strings.TrimPrefix(err.Error(), config.ErrInvalidSettings.Error()+": "), http.StatusBadRequest)
		return
	case err != nil:
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	out := map[string]any{"id": id, "torrent_clients": maskClients(after.TorrentClients)}
	c, there := clientByID(after, id)
	if !there || !c.Enabled {
		d.direct.drop(id)
	}
	if got != nil {
		if got.client != nil && c.Enabled {
			d.direct.keep(c, got.client)
		}
		out["version"] = got.version
		d.logInfof("clients: connected to %s (%s %s)", c.Name, c.Kind, got.version)
		startSettle(d, quiConfOf(before)) // also when nothing changed: it may not have been read for a while
	} else {
		settleTorrentStats(d, before, after)
	}
	jsonOK(w, out)
}

// freeClientName returns name, with a number where a client already has it.
func freeClientName(have []models.TorrentClient, name string) string {
	free := name
	for n := 2; slices.ContainsFunc(have, func(c models.TorrentClient) bool { return strings.EqualFold(c.Name, free) }); n++ {
		free = fmt.Sprintf("%s %d", name, n)
	}
	return free
}

// maskClients is the list as the page may see it.
func maskClients(in []models.TorrentClient) []models.TorrentClient {
	out := append([]models.TorrentClient{}, in...)
	for i := range out {
		if out[i].Password != "" {
			out[i].Password = maskedKey
		}
	}
	return out
}

// clientAddress tidies a typed or pasted address: http:// when there is no
// scheme, and none of what a page adds after it.
func clientAddress(raw string) (string, error) {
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

// GET /api/clients/{id}/stats — the numbers for a client's bar, under the names
// qui has for them. ?instance=N says which of a qui's.
func clientStats(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		set := d.Cfg.Settings()
		c, ok := clientByID(set, chi.URLParam(r, "id"))
		if !ok || !c.Enabled {
			jsonOK(w, map[string]any{"error": "not_connected"})
			return
		}
		source := c.ID
		var out map[string]any
		var err error
		if c.Kind == models.ClientQUI {
			// A whole number, so that it can't steer the request path.
			instance, bad := strconv.Atoi(r.URL.Query().Get("instance"))
			if bad != nil {
				jsonError(w, "invalid instance", http.StatusBadRequest)
				return
			}
			source = instanceSource(c.ID, instance)
			out, err = quiBar(c, instance)
		} else {
			out, err = directBar(d.direct.client(c))
		}
		if err != nil {
			jsonOK(w, map[string]any{"error": torrentclient.Code(err)})
			return
		}
		// From the last refresh, and only while the counts are on.
		if n, ok := d.quiNeeds.get(source); ok && set.QUIAlertsEnabled {
			out["need_seeding"] = n
			if n.unregistered != nil {
				out["unregistered"] = *n.unregistered
			}
		}
		jsonOK(w, out)
	}
}

func directBar(client torrentclient.Client) (map[string]any, error) {
	bar, err := client.Bar()
	if err != nil {
		return nil, err
	}
	return map[string]any{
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
	}, nil
}

// GET /api/clients/{id}/instances — a qui's instances, for their names and to
// choose from.
func clientInstances(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, ok := clientByID(d.Cfg.Settings(), chi.URLParam(r, "id"))
		if !ok || c.Kind != models.ClientQUI {
			jsonError(w, "not_found", http.StatusNotFound)
			return
		}
		list, err := quiInstances(c.URL, c.Password)
		if err != nil {
			jsonError(w, torrentclient.Code(err), http.StatusBadGateway)
			return
		}
		jsonOK(w, list)
	}
}

// GET /api/clients/{id}/same → {"same_as": "qui/1"}: which of the others this
// one turns out to be, "" for none, so that the page can offer to make it the
// backup. It reads the torrents of both.
func clientSame(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		set := d.Cfg.Settings()
		c, ok := clientByID(set, chi.URLParam(r, "id"))
		if !ok {
			jsonError(w, "not_found", http.StatusNotFound)
			return
		}
		same := ""
		if c.Enabled {
			same = sameSource(d, set, c)
		}
		jsonOK(w, map[string]string{"same_as": same})
	}
}
