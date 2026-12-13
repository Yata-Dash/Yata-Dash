// security.go — defense-in-depth HTTP middleware: response headers and
// cross-site request blocking for the browser-facing API.
package api

import (
	"net/http"
	"net/url"
	"strings"
)

// securityHeaders sets defensive headers on every response. X-Frame-Options
// is SAMEORIGIN (not DENY): framing a logged-in Yata from another origin
// enables clickjacking, but same-origin embeds keep working.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("Referrer-Policy", "no-referrer")
		// Script runs only from Yata's own files: the page has no inline script
		// or handlers, so markup an escaping bug lets through stays inert.
		// style-src stays open because the page sets inline styles.
		h.Set("Content-Security-Policy", "script-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'self'")
		next.ServeHTTP(w, r)
	})
}

// blockCrossSite rejects state-changing API requests that a browser marks as
// coming from another site. Simple cross-site POSTs skip CORS preflight, and
// SameSite=Lax drops the session cookie on them — which is exactly the
// "not logged in" state the recovery reset requires — so without this guard
// any web page the user visits could blindly POST to a reachable instance
// (worst case: /api/auth/reset wiping all data; on an unconfigured open
// instance, any settings/tracker mutation). Non-browser clients (curl,
// scripts, integrations) send neither Sec-Fetch-Site nor Origin and pass.
func blockCrossSite(d *Deps) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case http.MethodGet, http.MethodHead, http.MethodOptions:
				next.ServeHTTP(w, r)
				return
			}
			// A userscript's or an extension's request may be marked cross-site,
			// so a token gets in here, the one route a token may write to.
			// Security: nowhere else, or a leaked token would open every route
			// of an instance with no account set up.
			if r.URL.Path == "/api/logins" {
				if _, ok := requestToken(d, r); ok {
					next.ServeHTTP(w, r)
					return
				}
			}
			if refusedCrossSite(d, w, r) {
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// sameSiteOnly applies the same check to a GET that makes Yata contact
// another service: the qui stats the page polls, which send the stored qui
// key. Only the page calls it: it takes the login session, never an API
// token. A cross-site navigation carries the Lax session cookie, so without
// this any page the user visited could make Yata contact qui whenever it liked.
//
// A request with neither Sec-Fetch-Site nor Origin passes (crossSite), so a
// browser too old to send Sec-Fetch-Site on a navigation is not covered.
func sameSiteOnly(d *Deps) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if refusedCrossSite(d, w, r) {
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// refusedCrossSite answers 403 to a request a browser marks as cross-site
// and reports whether it did.
func refusedCrossSite(d *Deps, w http.ResponseWriter, r *http.Request) bool {
	if !crossSite(r) {
		return false
	}
	d.logWarnf("security: blocked cross-site %s %s from %s (origin %q)",
		r.Method, r.URL.Path, clientIP(d, r), r.Header.Get("Origin"))
	jsonError(w, "cross_site_request_blocked", http.StatusForbidden)
	return true
}

// crossSite reports whether the request originated from another site.
func crossSite(r *http.Request) bool {
	// Modern browsers label every request; trust that first.
	sameSite := false
	switch strings.ToLower(r.Header.Get("Sec-Fetch-Site")) {
	case "cross-site":
		return true
	case "same-origin", "none": // none = user-initiated (address bar)
		return false
	case "same-site":
		// Security: same-site ignores the port and covers sibling subdomains,
		// which still get our Lax cookie, so it must pass the Origin check.
		sameSite = true
	}
	// Fallback: browsers have sent Origin on cross-origin writes for over a
	// decade — compare its host against the request host. "null" (sandboxed
	// iframe / opaque redirect) never matches and is blocked. No Origin at
	// all = not a browser write — allow, unless Sec-Fetch-Site said same-site.
	origin := r.Header.Get("Origin")
	if origin == "" {
		return sameSite
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return true
	}
	return !strings.EqualFold(u.Host, r.Host)
}
