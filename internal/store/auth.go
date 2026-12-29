package store

import (
	"database/sql"
	"errors"
	"time"
)

// User is the single application account (basic auth). There is at most one row.
type User struct {
	Username     string
	PasswordHash string
	CreatedAt    int64
	// TOTPSecret is set as soon as enrolment starts, but is only in force once
	// TOTPEnabled is true — see the schema comment in store.go.
	TOTPSecret   string
	TOTPEnabled  bool
	TOTPLastStep int64
	// WeakPassword marks an account whose password predates the current length
	// floor. Set on login (the only moment the plaintext is available), cleared
	// whenever the password is set anew.
	WeakPassword bool
}

// GetUser returns the configured account, or ok=false when none exists.
func (d *DB) GetUser() (User, bool, error) {
	var u User
	var totpEnabled, weak int
	err := d.sql.QueryRow(
		`SELECT username, password_hash, created_at, totp_secret, totp_enabled, totp_last_step, weak_password
		   FROM auth WHERE id = 1`).
		Scan(&u.Username, &u.PasswordHash, &u.CreatedAt, &u.TOTPSecret, &totpEnabled, &u.TOTPLastStep, &weak)
	if err == sql.ErrNoRows {
		return User{}, false, nil
	}
	if err != nil {
		return User{}, false, err
	}
	u.TOTPEnabled, u.WeakPassword = totpEnabled == 1, weak == 1
	return u, true, nil
}

// SetUser creates or replaces the single account. Setting a password always
// clears the weak-password flag: every write goes through the current policy.
func (d *DB) SetUser(username, passwordHash string) error {
	_, err := d.sql.Exec(
		`INSERT INTO auth (id, username, password_hash, created_at) VALUES (1, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET username = excluded.username,
		                               password_hash = excluded.password_hash,
		                               weak_password = 0`,
		username, passwordHash, time.Now().Unix())
	return err
}

// CreateFirstUser creates the account only if none exists, reporting whether
// it did. Unlike SetUser's upsert, racing setups get exactly one winner.
func (d *DB) CreateFirstUser(username, passwordHash string) (bool, error) {
	res, err := d.sql.Exec(
		`INSERT INTO auth (id, username, password_hash, created_at) VALUES (1, ?, ?, ?)
		 ON CONFLICT(id) DO NOTHING`,
		username, passwordHash, time.Now().Unix())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// SetWeakPassword records whether the account's current password meets the
// length floor. Called on successful login, where the plaintext is in hand.
func (d *DB) SetWeakPassword(weak bool) error {
	v := 0
	if weak {
		v = 1
	}
	_, err := d.sql.Exec(`UPDATE auth SET weak_password = ? WHERE id = 1`, v)
	return err
}

// StartTOTP stores a pending secret, replacing one from an earlier start and
// resetting the replay counter. With 2FA already on it changes nothing and
// returns ErrTOTPAlreadyEnabled: the check and the write are one statement, so
// a start that began before another tab's enable can't switch 2FA off again.
func (d *DB) StartTOTP(secret string) error {
	res, err := d.sql.Exec(
		`UPDATE auth SET totp_secret = ?, totp_last_step = 0 WHERE id = 1 AND totp_enabled = 0`, secret)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 1 {
		return err
	}
	if _, ok, err := d.GetUser(); err != nil || !ok {
		return errors.Join(errors.New("no account to set two-factor authentication up for"), err)
	}
	return ErrTOTPAlreadyEnabled
}

// ConsumeTOTPStep spends a time step, so a code observed in transit can't be
// replayed for the rest of its 30-second window. It reports false when that
// step (or a later one) was already spent: the check and the write are one
// statement, so two logins racing with the same code can't both succeed.
func (d *DB) ConsumeTOTPStep(step int64) (bool, error) {
	res, err := d.sql.Exec(
		`UPDATE auth SET totp_last_step = ? WHERE id = 1 AND totp_last_step < ?`, step, step)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// DisableTOTP clears 2FA entirely, including any unused recovery codes.
func (d *DB) DisableTOTP() error {
	_, err := d.DisableTOTPSpending("", time.Now())
	return err
}

// DisableTOTPSpending is DisableTOTP in the same write that spends the unused
// recovery code spend, reporting whether spend matched.
func (d *DB) DisableTOTPSpending(spend string, now time.Time) (bool, error) {
	return d.withSpentCode(spend, now, func(tx *sql.Tx) error {
		if _, err := tx.Exec(
			`UPDATE auth SET totp_secret = '', totp_enabled = 0, totp_last_step = 0 WHERE id = 1`); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM recovery_codes`)
		return err
	})
}

// Refusals of StartTOTP and EnableTOTP, for an account read before another
// request changed things: 2FA is already on, or the pending secret was
// replaced or cleared (setup restarted or cancelled elsewhere), so the code
// just checked belongs to a secret that no longer applies.
var (
	ErrTOTPAlreadyEnabled = errors.New("two-factor authentication is already enabled")
	ErrTOTPSetupChanged   = errors.New("two-factor setup changed since the code was checked")
)

// EnableTOTP switches 2FA on for the pending secret in one transaction: it
// spends the enrolment step and replaces the recovery codes together, or does
// nothing. Of two racing enables only one issues recovery codes; the other
// gets ErrTOTPAlreadyEnabled, and an enable for a replaced secret gets
// ErrTOTPSetupChanged.
func (d *DB) EnableTOTP(secret string, step int64, hashes []string, now time.Time) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(
		`UPDATE auth SET totp_enabled = 1, totp_last_step = ? WHERE id = 1 AND totp_enabled = 0 AND totp_secret = ?`,
		step, secret)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		var enabled bool
		if err := tx.QueryRow(`SELECT totp_enabled FROM auth WHERE id = 1`).Scan(&enabled); err != nil {
			return err
		}
		if enabled {
			return ErrTOTPAlreadyEnabled
		}
		return ErrTOTPSetupChanged
	}
	if _, err := tx.Exec(`DELETE FROM recovery_codes`); err != nil {
		return err
	}
	for _, h := range hashes {
		if _, err := tx.Exec(
			`INSERT INTO recovery_codes (hash, created_at) VALUES (?, ?)`, h, now.Unix()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ReplaceRecoveryCodes swaps the whole set for a freshly generated one. Codes
// are stored hashed; the caller shows the plaintext once and then forgets it.
func (d *DB) ReplaceRecoveryCodes(hashes []string, now time.Time) error {
	_, err := d.replaceRecoveryCodes("", hashes, now)
	return err
}

// ReplaceRecoveryCodesSpending spends the unused code spend and swaps in the
// new set in one transaction, reporting whether spend matched. A failed write
// leaves spend unused, so it still works for another try.
func (d *DB) ReplaceRecoveryCodesSpending(spend string, hashes []string, now time.Time) (bool, error) {
	return d.replaceRecoveryCodes(spend, hashes, now)
}

func (d *DB) replaceRecoveryCodes(spend string, hashes []string, now time.Time) (bool, error) {
	return d.withSpentCode(spend, now, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM recovery_codes`); err != nil {
			return err
		}
		for _, h := range hashes {
			if _, err := tx.Exec(
				`INSERT INTO recovery_codes (hash, created_at) VALUES (?, ?)`, h, now.Unix()); err != nil {
				return err
			}
		}
		return nil
	})
}

// withSpentCode runs write in a transaction that first spends the unused
// recovery code spend, reporting whether spend matched; write isn't run when
// it doesn't. A failed write leaves spend unused, as it may be the account's
// last way past 2FA. An empty spend runs write alone.
func (d *DB) withSpentCode(spend string, now time.Time, write func(tx *sql.Tx) error) (bool, error) {
	tx, err := d.sql.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if spend != "" {
		res, err := tx.Exec(
			`UPDATE recovery_codes SET used_at = ? WHERE hash = ? AND used_at = 0`, now.Unix(), spend)
		if err != nil {
			return false, err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return false, err
		}
	}
	if err := write(tx); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// UseRecoveryCode consumes an unused code by hash, reporting whether it matched.
// The UPDATE's own affected-row count is the check, so two concurrent logins
// can't both spend the same code.
func (d *DB) UseRecoveryCode(hash string, now time.Time) (bool, error) {
	res, err := d.sql.Exec(
		`UPDATE recovery_codes SET used_at = ? WHERE hash = ? AND used_at = 0`, now.Unix(), hash)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// RecoveryCodesLeft counts codes still available to spend.
func (d *DB) RecoveryCodesLeft() (int, error) {
	var n int
	err := d.sql.QueryRow(`SELECT COUNT(*) FROM recovery_codes WHERE used_at = 0`).Scan(&n)
	return n, err
}

// DeleteUser removes the account and invalidates every session.
func (d *DB) DeleteUser() error {
	_, err := d.DeleteUserSpending("", time.Now())
	return err
}

// DeleteUserSpending is DeleteUser in the same write that spends the unused
// recovery code spend, reporting whether spend matched.
func (d *DB) DeleteUserSpending(spend string, now time.Time) (bool, error) {
	return d.withSpentCode(spend, now, func(tx *sql.Tx) error {
		for _, q := range []string{`DELETE FROM auth WHERE id = 1`, `DELETE FROM sessions`, `DELETE FROM recovery_codes`} {
			if _, err := tx.Exec(q); err != nil {
				return err
			}
		}
		return nil
	})
}

// CreateSession stores a session token valid until expiresAt.
func (d *DB) CreateSession(token string, expiresAt time.Time) error {
	_, err := d.CreateSessionSpending("", token, expiresAt, time.Now())
	return err
}

// CreateSessionSpending is CreateSession in the same write that spends the
// unused recovery code spend, reporting whether spend matched.
func (d *DB) CreateSessionSpending(spend, token string, expiresAt, now time.Time) (bool, error) {
	return d.withSpentCode(spend, now, func(tx *sql.Tx) error {
		_, err := tx.Exec(
			`INSERT INTO sessions (token, created_at, expires_at) VALUES (?, ?, ?)`,
			token, now.Unix(), expiresAt.Unix())
		return err
	})
}

// SessionValid reports whether the token exists and has not expired.
func (d *DB) SessionValid(token string, now time.Time) (bool, error) {
	if token == "" {
		return false, nil
	}
	var expiresAt int64
	err := d.sql.QueryRow(`SELECT expires_at FROM sessions WHERE token = ?`, token).Scan(&expiresAt)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return expiresAt > now.Unix(), nil
}

// DeleteSession removes a single session (logout).
func (d *DB) DeleteSession(token string) error {
	_, err := d.sql.Exec(`DELETE FROM sessions WHERE token = ?`, token)
	return err
}

// ClearSessions removes every session (e.g. after a password change).
func (d *DB) ClearSessions() error {
	_, err := d.sql.Exec(`DELETE FROM sessions`)
	return err
}

// ClearSessionsExcept removes every session but the one given. An empty
// token keeps nothing.
func (d *DB) ClearSessionsExcept(token string) error {
	_, err := d.sql.Exec(`DELETE FROM sessions WHERE token != ?`, token)
	return err
}

// PruneSessions deletes expired sessions (housekeeping).
func (d *DB) PruneSessions(now time.Time) error {
	_, err := d.sql.Exec(`DELETE FROM sessions WHERE expires_at < ?`, now.Unix())
	return err
}
