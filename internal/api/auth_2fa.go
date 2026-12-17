package api

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/store"
)

// Two-factor enrolment. The flow is deliberately two-stage — start, then
// enable — because a secret that has never round-tripped through the user's
// authenticator is a lockout waiting to happen: a mistyped manual entry, a
// phone whose clock is wrong, an app that failed to save. Nothing is switched
// on until a code generated from the secret has been checked.

// totpIssuer labels the entry in the authenticator app's list.
const totpIssuer = "Yata"

// requireSession is the shared guard for the 2FA handlers, which validate the
// session themselves rather than sitting behind the router middleware.
func requireSession(d *Deps, w http.ResponseWriter, r *http.Request) bool {
	if !isAuthenticated(d, r) {
		jsonError(w, "unauthorized", http.StatusUnauthorized)
		return false
	}
	return true
}

// Enabling, disabling or re-issuing recovery codes are takeover-grade, so a
// session alone is not enough: each re-checks via verifyAccountHolder.

// totpStart generates a candidate secret and returns everything needed to
// enrol: the QR image, the otpauth URI behind it, and the grouped secret for
// anyone typing it in by hand. The secret is stored but stays inert until
// totpEnable succeeds.
func totpStart(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requireSession(d, w, r) {
			return
		}
		u, ok := verifyAccountHolder(d, w, r, decodeCreds(r), "two-factor setup", false)
		if !ok {
			return
		}
		if u.TOTPEnabled {
			jsonError(w, "totp_already_enabled", http.StatusConflict)
			return
		}
		secret, err := newTOTPSecret()
		if err != nil {
			jsonError(w, "secret_error", http.StatusInternalServerError)
			return
		}
		if err := d.DB.SetTOTPSecret(secret, false); err != nil {
			jsonError(w, "store_error", http.StatusInternalServerError)
			return
		}
		uri := totpURI(totpIssuer, u.Username, secret)
		// A QR failure is not fatal — manual entry still works, so the panel
		// degrades to the typed secret rather than blocking enrolment.
		svg, err := qrSVG(uri)
		if err != nil {
			d.logWarnf("auth: could not render 2FA QR code: %v", err)
			svg = ""
		}
		jsonOK(w, map[string]any{
			"secret":         groupSecret(secret),
			"secret_compact": secret,
			"uri":            uri,
			"qr_svg":         svg,
		})
	}
}

// totpEnable switches 2FA on once the user proves the secret works, and issues
// the recovery codes. The codes are returned exactly once — only their hashes
// are kept — so the response is the user's single chance to save them.
func totpEnable(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requireSession(d, w, r) {
			return
		}
		c := decodeCreds(r)
		u, ok, err := d.DB.GetUser()
		if err != nil || !ok {
			jsonError(w, "store_error", http.StatusInternalServerError)
			return
		}
		if u.TOTPEnabled {
			jsonError(w, "totp_already_enabled", http.StatusConflict)
			return
		}
		if u.TOTPSecret == "" {
			jsonError(w, "no_pending_secret", http.StatusBadRequest)
			return
		}
		now := time.Now()
		step, valid := verifyTOTP(u.TOTPSecret, strings.TrimSpace(c.Code), now, u.TOTPLastStep)
		if !valid {
			jsonStatus(w, http.StatusBadRequest, map[string]any{"error": "totp_invalid"})
			return
		}
		codes, hashes, err := newRecoveryCodes()
		if err != nil {
			jsonError(w, "secret_error", http.StatusInternalServerError)
			return
		}
		// One transaction: 2FA on, the enrolment code spent (so it can't be
		// replayed against the login form) and the recovery codes stored, or
		// none of it. Losing a race to another enable is a conflict, not a
		// second set of codes.
		switch err := d.DB.EnableTOTP(u.TOTPSecret, step, hashes, now); {
		case errors.Is(err, store.ErrTOTPAlreadyEnabled):
			jsonError(w, "totp_already_enabled", http.StatusConflict)
			return
		case errors.Is(err, store.ErrTOTPSetupChanged):
			// Set up again or cancelled in another tab: the code was right for
			// a secret that is no longer the pending one, and 2FA is still off.
			jsonError(w, "totp_setup_changed", http.StatusConflict)
			return
		case err != nil:
			jsonError(w, "store_error", http.StatusInternalServerError)
			return
		}
		// Security: other sessions got in on the password alone (possibly
		// leaked), so sign them out; keep the caller's, which proved the factor.
		var current string
		if ck, err := r.Cookie(sessionCookie); err == nil {
			current = ck.Value
		}
		if err := d.DB.ClearSessionsExcept(current); err != nil {
			d.logWarnf("auth: could not sign out other sessions after enabling 2FA: %v", err)
		}
		d.logInfof("auth: two-factor authentication enabled for %q", u.Username)
		jsonOK(w, map[string]any{"ok": true, "recovery_codes": codes})
	}
}

// totpDisable turns 2FA off. It needs the password AND a current second
// factor: if a session alone could disable it, an attacker who got past the
// first factor would simply remove the second.
func totpDisable(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requireSession(d, w, r) {
			return
		}
		// A wrong code counts towards the lockout like a wrong password.
		u, ok := verifyAccountHolder(d, w, r, decodeCreds(r), "two-factor disable", true)
		if !ok {
			return
		}
		if !u.TOTPEnabled {
			jsonError(w, "totp_not_enabled", http.StatusBadRequest)
			return
		}
		if err := d.DB.DisableTOTP(); err != nil {
			jsonError(w, "store_error", http.StatusInternalServerError)
			return
		}
		d.logWarnf("auth: two-factor authentication disabled for %q", u.Username)
		jsonOK(w, map[string]any{"ok": true})
	}
}

// totpRegenerateRecovery issues a fresh set of codes, invalidating the old
// ones. For when the saved list is lost, or most of it has been spent.
// Security: it needs a current second factor, since each new code is one. With
// the password alone, a stolen session could issue itself a way past 2FA.
func totpRegenerateRecovery(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requireSession(d, w, r) {
			return
		}
		// Made before the check, so nothing is spent if this fails.
		codes, hashes, err := newRecoveryCodes()
		if err != nil {
			jsonError(w, "secret_error", http.StatusInternalServerError)
			return
		}
		// A recovery code is spent in the same write that replaces the set, so
		// a failed write leaves it working: it may be the account's last one.
		replaced := false
		spend := func(u store.User, code string, now time.Time) (bool, error) {
			if !looksLikeRecoveryCode(code) {
				ok, _, err := consumeSecondFactor(d, u, code, now)
				return ok, err
			}
			ok, err := d.DB.ReplaceRecoveryCodesSpending(hashRecoveryCode(code), hashes, now)
			replaced = ok && err == nil
			return ok, err
		}
		u, ok := verifyAccountHolderSpending(d, w, r, decodeCreds(r), "recovery code regeneration", spend)
		if !ok {
			return
		}
		if !u.TOTPEnabled {
			jsonError(w, "totp_not_enabled", http.StatusBadRequest)
			return
		}
		if !replaced {
			if err := d.DB.ReplaceRecoveryCodes(hashes, time.Now()); err != nil {
				jsonError(w, "store_error", http.StatusInternalServerError)
				return
			}
		}
		d.logInfof("auth: two-factor recovery codes regenerated")
		jsonOK(w, map[string]any{"ok": true, "recovery_codes": codes})
	}
}
