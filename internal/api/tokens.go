// tokens.go — Yata-issued API tokens for integrations (homelab dashboards,
// scripts, other apps). Each token has a list of what it may do, and is
// accepted ONLY on the integration endpoints (the requireAuthOrToken routes in
// server.go); the rest of the API stays session-only. A leaked token can
// never change a setting or read tracker credentials: the one thing a token
// can write, if it was given accessLogins, is "logged in just now".
//
// The plaintext token ("yata_" + 40 hex chars) is returned exactly once at
// creation; only its SHA-256 hash is stored. Management (list/create/revoke)
// lives behind the normal session auth.
package api

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Yata-Dash/Yata-Dash/internal/store"
)

// tokenPrefix marks Yata tokens so they're recognisable in configs and logs.
const tokenPrefix = "yata_"

// tokenNameMax keeps labels presentable in the Settings list.
const tokenNameMax = 64

// What a token can be allowed to do: one per integration endpoint.
const (
	accessSummary    = "summary"
	accessHighlights = "highlights"
	accessHistory    = "history"
	accessStanding   = "standing"
	accessLogins     = "logins" // record a login (logins.go)
)

// allAccess is every permission, in the order they're stored and shown.
var allAccess = []string{accessSummary, accessHighlights, accessHistory, accessStanding, accessLogins}

// readAccess is everything that only reads: what a token created without any
// listed gets. A token made before a permission existed never gains it by
// itself.
var readAccess = []string{accessSummary, accessHighlights, accessHistory, accessStanding}

// cleanAccess puts a requested list in order without repeats, or returns the
// error to answer with.
func cleanAccess(want []string) ([]string, string) {
	for _, a := range want {
		if !slices.Contains(allAccess, a) {
			return nil, "unknown_access"
		}
	}
	out := []string{}
	for _, a := range allAccess {
		if slices.Contains(want, a) {
			out = append(out, a)
		}
	}
	if len(out) == 0 {
		return nil, "access_required"
	}
	return out, ""
}

func registerTokens(r chi.Router, d *Deps) {
	r.Get("/tokens", listTokens(d))
	r.Post("/tokens", createToken(d))
	r.Patch("/tokens/{id}", updateToken(d))
	r.Delete("/tokens/{id}", deleteToken(d))
}

// tokenView is the safe list representation — no hash, no plaintext.
type tokenView struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Prefix     string `json:"prefix"`
	CreatedAt  int64  `json:"created_at"`
	LastUsedAt int64  `json:"last_used_at"` // 0 = never used
	// Access is what it may do.
	Access []string `json:"access"`
}

func toTokenView(t store.APIToken) tokenView {
	return tokenView{ID: t.ID, Name: t.Name, Prefix: t.Prefix, CreatedAt: t.CreatedAt, LastUsedAt: t.LastUsedAt, Access: tokenAccess(t)}
}

func tokenAccess(t store.APIToken) []string {
	return strings.Split(t.Access, ",")
}

// GET /api/tokens — list token metadata, newest first.
func listTokens(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		list, err := d.DB.ListAPITokens()
		if err != nil {
			jsonError(w, "store_error", http.StatusInternalServerError)
			return
		}
		out := make([]tokenView, 0, len(list))
		for _, t := range list {
			out = append(out, toTokenView(t))
		}
		jsonOK(w, out)
	}
}

// POST /api/tokens {"name": "...", "access": ["summary"]} — create a token.
// The response carries the plaintext token ONCE; it is not stored and cannot
// be shown again.
func createToken(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name   string    `json:"name"`
			Access *[]string `json:"access"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		name := strings.TrimSpace(body.Name)
		if name == "" {
			jsonError(w, "name_required", http.StatusBadRequest)
			return
		}
		if len(name) > tokenNameMax {
			name = name[:tokenNameMax]
		}
		access := readAccess
		if body.Access != nil {
			var problem string
			if access, problem = cleanAccess(*body.Access); problem != "" {
				jsonError(w, problem, http.StatusBadRequest)
				return
			}
		}

		raw := make([]byte, 20)
		_, _ = rand.Read(raw)
		token := tokenPrefix + hex.EncodeToString(raw)
		rec := store.APIToken{
			ID:        newID(),
			Name:      name,
			Prefix:    token[:len(tokenPrefix)+8] + "…",
			Hash:      hashToken(token),
			CreatedAt: time.Now().Unix(),
			Access:    strings.Join(access, ","),
		}
		if err := d.DB.CreateAPIToken(rec); err != nil {
			jsonError(w, "store_error", http.StatusInternalServerError)
			return
		}
		d.logInfof("tokens: created API token %q (%s): %s", name, rec.Prefix, strings.Join(access, ", "))
		jsonOK(w, map[string]any{"token": token, "info": toTokenView(rec)})
	}
}

// PATCH /api/tokens/{id} {"access": ["summary"]} — change what a token may do,
// from its next request on.
func updateToken(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		var body struct {
			Access []string `json:"access"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			jsonError(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		access, problem := cleanAccess(body.Access)
		if problem != "" {
			jsonError(w, problem, http.StatusBadRequest)
			return
		}
		found, err := d.DB.SetAPITokenAccess(id, strings.Join(access, ","))
		if err != nil {
			jsonError(w, "store_error", http.StatusInternalServerError)
			return
		}
		if !found {
			jsonError(w, "not_found", http.StatusNotFound)
			return
		}
		d.logInfof("tokens: API token %s may now: %s", id, strings.Join(access, ", "))
		jsonOK(w, map[string]any{"ok": true, "access": access})
	}
}

// DELETE /api/tokens/{id} — revoke a token immediately.
func deleteToken(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		found, err := d.DB.DeleteAPIToken(id)
		if err != nil {
			jsonError(w, "store_error", http.StatusInternalServerError)
			return
		}
		if !found {
			jsonError(w, "not_found", http.StatusNotFound)
			return
		}
		d.logInfof("tokens: API token revoked (%s)", id)
		jsonOK(w, map[string]any{"ok": true})
	}
}

// ── Token authentication (integration endpoints) ────────────────────────────

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// tokenFromRequest extracts a presented API token. Precedence: Authorization
// Bearer, X-Api-Token header, ?token= query (documented last resort — query
// strings end up in logs). Only "yata_"-prefixed values are considered so
// tracker Bearer tokens pasted in the wrong place can't be mistaken for ours.
func tokenFromRequest(r *http.Request) string {
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		if t := strings.TrimSpace(strings.TrimPrefix(h, "Bearer ")); strings.HasPrefix(t, tokenPrefix) {
			return t
		}
	}
	if t := strings.TrimSpace(r.Header.Get("X-Api-Token")); strings.HasPrefix(t, tokenPrefix) {
		return t
	}
	if t := r.URL.Query().Get("token"); strings.HasPrefix(t, tokenPrefix) {
		return t
	}
	return ""
}

// tokenTouchMinAge throttles last-used writes — a dashboard polling every few
// seconds shouldn't turn into a DB write per request.
const tokenTouchMinAge = 60 * time.Second

// requestToken returns the valid API token a request carries, if any.
func requestToken(d *Deps, r *http.Request) (store.APIToken, bool) {
	token := tokenFromRequest(r)
	if token == "" {
		return store.APIToken{}, false
	}
	rec, ok, err := d.DB.APITokenByHash(hashToken(token))
	return rec, err == nil && ok
}

// requireAuthOrToken gates an integration endpoint: a normal login session
// works (the SPA), and so does an API token allowed `access`.
func requireAuthOrToken(d *Deps, access string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Token first, and a valid one settles it: "last used" ticks even on
			// an instance without login protection (where isAuthenticated is
			// always true), and a token that may not do this is refused there
			// too, rather than breaking on the day a login is set up.
			if rec, ok := requestToken(d, r); ok {
				if now := time.Now(); now.Sub(time.Unix(rec.LastUsedAt, 0)) >= tokenTouchMinAge {
					_ = d.DB.TouchAPIToken(rec.ID, now)
				}
				if !slices.Contains(tokenAccess(rec), access) {
					jsonError(w, "token_lacks_access", http.StatusForbidden)
					return
				}
			} else if !isAuthenticated(d, r) {
				jsonError(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
