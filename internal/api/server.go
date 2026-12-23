// Package api wires the HTTP server: routes, static file serving, and the
// JSON handlers. One file per route group.
package api

import (
	"net/http"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/Yata-Dash/Yata-Dash/internal/config"
	"github.com/Yata-Dash/Yata-Dash/internal/defs"
	"github.com/Yata-Dash/Yata-Dash/internal/fetch"
	"github.com/Yata-Dash/Yata-Dash/internal/logging"
	"github.com/Yata-Dash/Yata-Dash/internal/notify"
	"github.com/Yata-Dash/Yata-Dash/internal/pathways"
	"github.com/Yata-Dash/Yata-Dash/internal/stats"
	"github.com/Yata-Dash/Yata-Dash/internal/store"
	"github.com/Yata-Dash/Yata-Dash/internal/version"
)

// Deps bundles everything the handlers need.
type Deps struct {
	Cfg     *config.Manager
	DB      *store.DB
	Reg     *defs.Registry
	Fetch   *fetch.Client
	Stats   *stats.Engine
	Log     *logging.Logger
	Alerts  *notify.Engine
	BaseDir string // directory containing static/ and templates/
	// DefsFile is where newer definitions from an update are kept.
	DefsFile string
	// AllowedHosts are extra hostnames this instance answers to, beyond IP
	// literals and localhost — a reverse proxy's domain, typically. "*"
	// disables the check. See hostguard.go for why the default is narrow.
	AllowedHosts []string

	quiNeeds quiNeedCache
	direct   directHolder
	// clientsMissed is how many refreshes in a row each torrent client has
	// missed. The refresh loop's alone.
	clientsMissed map[string]int
	blocks        indexerBlocks

	paths atomic.Pointer[pathways.Data]
	found foundDefs
	// changingDefs is held from reading the definitions again until all that
	// depends on them has followed (definitionsChanged).
	changingDefs sync.Mutex
}

// Paths is the pathways dataset; nil hides the feature.
func (d *Deps) Paths() *pathways.Data { return d.paths.Load() }

// SetPaths replaces the pathways dataset.
func (d *Deps) SetPaths(p *pathways.Data) { d.paths.Store(p) }

// LoadPathways takes the pathways dataset the definitions were loaded with. One
// that is missing or can't be read leaves the dataset in use as it is.
func LoadPathways(d *Deps) {
	p, err := pathways.Parse(d.Reg.Routes())
	if err != nil {
		d.logWarnf("pathways: no route data (%v)", err)
		return
	}
	d.SetPaths(p)
	d.logInfof("pathways: %d routes loaded (source: %s, fetched %s)", len(p.Routes), p.Source.Name, p.Source.Fetched)
}

// compressible lists the response types worth gzipping; text/plain and
// text/csv downloads are deliberately left out.
var compressible = []string{
	"application/json", "text/html", "text/css",
	"application/javascript", "text/javascript", "image/svg+xml",
}

// compressResponses gzips (or deflates) responses for clients that accept it.
// Range requests bypass it: a gzipped 206 would match neither the stored
// byte range nor a decodable stream. The bypass still sets Vary so caches
// don't mix the two.
func compressResponses(next http.Handler) http.Handler {
	compressed := middleware.Compress(5, compressible...)(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" {
			w.Header().Add("Vary", "Accept-Encoding")
			next.ServeHTTP(w, r)
			return
		}
		compressed.ServeHTTP(w, r)
	})
}

// NewRouter builds the full application router.
func NewRouter(d *Deps) http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.Recoverer)
	// Before anything else: a request arriving under a hostname we do not
	// answer to is a DNS-rebinding attempt, and the cross-site check below
	// cannot see it — the browser reports such a request as same-origin.
	r.Use(hostGuard(d))
	r.Use(securityHeaders)
	r.Use(compressResponses)
	// No CORS headers: the SPA is served from the same origin as the API, so
	// it never makes a cross-origin request. Emitting "Access-Control-Allow-
	// Origin: *" would let any website the user visits read an unauthenticated
	// instance's responses (e.g. /api/config/export — API keys + cookies) when
	// it's reachable from the browser (localhost/LAN). Cross-origin reads stay
	// blocked by the browser's same-origin policy.

	r.Route("/api", func(api chi.Router) {
		// Request/path tracing — emitted at Trace so Debug stays readable;
		// set the level to "trace" in the Logs tab to see every call.
		if d.Log != nil {
			api.Use(requestLogger(d.Log))
		}
		// Reject state-changing requests browsers mark as cross-site — simple
		// POSTs skip CORS preflight, so this is the only thing stopping a
		// malicious web page from blindly POSTing at a reachable instance.
		api.Use(blockCrossSite(d))
		// Public — reachable without a session.
		api.Get("/version", func(w http.ResponseWriter, _ *http.Request) {
			jsonOK(w, map[string]string{"version": version.Version})
		})
		registerAuth(api, d)

		// Integration surface — a login session works here, or a Yata API token
		// (Settings → Integrations) that was given that access. Kept to
		// endpoints that expose no credentials and trigger no tracker traffic;
		// see docs/API.md.
		api.With(requireAuthOrToken(d, accessSummary)).Get("/summary", getSummary(d))
		api.With(requireAuthOrToken(d, accessHighlights)).Get("/highlights", getHighlights(d))
		api.With(requireAuthOrToken(d, accessHistory)).Get("/history/series", getHistorySeries(d))
		api.With(requireAuthOrToken(d, accessStanding)).Get("/standing", getStanding(d))
		api.With(requireAuthOrToken(d, accessLogins)).Post("/logins", recordLoginBySite(d))

		// Everything else requires a valid session once an account is
		// configured (basic auth to protect open ports).
		api.Group(func(pr chi.Router) {
			pr.Use(requireAuth(d))
			registerTokens(pr, d)
			registerTrackers(pr, d)
			registerStats(pr, d)
			registerScrape(pr, d)
			registerSettings(pr, d)
			registerDefs(pr, d)
			registerThemes(pr, d)
			registerClients(pr, d)
			registerProwlarr(pr, d)
			registerJackett(pr, d)
			registerPathways(pr, d)
			registerMock(pr, d)
			registerLogs(pr, d)
			registerConfigIO(pr, d)
			registerNotifications(pr, d)
			registerAlerts(pr, d)
			registerUpdates(pr, d)
		})
	})

	// Static assets + SPA shell.
	staticDir := filepath.Join(d.BaseDir, "static")
	r.Handle("/static/*", revalidate(http.StripPrefix("/static/", http.FileServer(http.Dir(staticDir)))))
	r.Get("/", revalidate(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		http.ServeFile(w, req, filepath.Join(d.BaseDir, "templates", "index.html"))
	})).ServeHTTP)
	return r
}

// revalidate marks a response no-cache: the browser keeps its copy but asks
// before each use, and an unchanged file answers 304 from its Last-Modified.
// Without it, browsers cache these files for a tenth of their age, so after
// an upgrade a page could run for hours on the old index.html, dashboard.css
// or dashboard.js, or on a mix of old and new.
func revalidate(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		h.ServeHTTP(w, req)
	})
}
