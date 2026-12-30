package store

import (
	"errors"
	"testing"
	"time"
)

// Enabling 2FA is all or nothing, and only once per pending secret (QV-02).
func TestEnableTOTPIsAllOrNothing(t *testing.T) {
	db := testDB(t)
	if _, err := db.CreateFirstUser("alice", "hash"); err != nil {
		t.Fatal(err)
	}
	if err := db.StartTOTP("PENDING"); err != nil {
		t.Fatal(err)
	}
	now := time.Now()

	// A different pending secret (replaced by a newer start) changes nothing,
	// and says so: 2FA is still off.
	if err := db.EnableTOTP("OTHER", 1000, []string{"x1"}, now); !errors.Is(err, ErrTOTPSetupChanged) {
		t.Fatalf("enable with a stale secret = %v, want ErrTOTPSetupChanged", err)
	}
	if u, _, _ := db.GetUser(); u.TOTPEnabled || u.TOTPLastStep != 0 {
		t.Fatalf("a refused enable changed the account: %+v", u)
	}
	if n, _ := db.RecoveryCodesLeft(); n != 0 {
		t.Fatalf("a refused enable stored %d recovery codes", n)
	}

	if err := db.EnableTOTP("PENDING", 1000, []string{"a1", "a2"}, now); err != nil {
		t.Fatalf("enable = %v, want nil", err)
	}
	u, _, _ := db.GetUser()
	if !u.TOTPEnabled || u.TOTPLastStep != 1000 {
		t.Fatalf("after enable: enabled=%v last_step=%d, want true and the enrolment step", u.TOTPEnabled, u.TOTPLastStep)
	}

	// A second enable (a racing request) neither succeeds nor replaces the codes.
	if err := db.EnableTOTP("PENDING", 1001, []string{"b1"}, now); !errors.Is(err, ErrTOTPAlreadyEnabled) {
		t.Fatalf("second enable = %v, want ErrTOTPAlreadyEnabled", err)
	}
	if used, _ := db.UseRecoveryCode("a1", now); !used {
		t.Error("the first enable's recovery codes were replaced")
	}
	if used, _ := db.UseRecoveryCode("b1", now); used {
		t.Error("the losing enable's recovery code was stored")
	}
}

// A failure after 2FA is switched on in the transaction (storing the recovery
// codes) rolls all of it back: 2FA stays off and the enrolment step unspent.
func TestEnableTOTPRollsBackAFailedCodeWrite(t *testing.T) {
	db := testDB(t)
	if _, err := db.CreateFirstUser("alice", "hash"); err != nil {
		t.Fatal(err)
	}
	if err := db.StartTOTP("PENDING"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.sql.Exec(`CREATE TRIGGER fail_codes BEFORE INSERT ON recovery_codes
		BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	if err := db.EnableTOTP("PENDING", 1000, []string{"a1"}, time.Now()); err == nil {
		t.Fatal("a failed recovery-code write was not reported")
	}
	u, _, _ := db.GetUser()
	if u.TOTPEnabled || u.TOTPLastStep != 0 {
		t.Fatalf("a failed enable changed the account: enabled=%v last_step=%d", u.TOTPEnabled, u.TOTPLastStep)
	}
}

// A start that read the account as "off" before another tab's enable must not
// undo it: 2FA stays on, with the secret and codes that were just set up.
func TestStartTOTPNeverUndoesAnEnable(t *testing.T) {
	db := testDB(t)
	if err := db.StartTOTP("A"); err == nil || errors.Is(err, ErrTOTPAlreadyEnabled) {
		t.Fatalf("start without an account = %v, want an error about that", err)
	}
	if _, err := db.CreateFirstUser("alice", "hash"); err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"A", "B"} { // a restarted setup replaces the pending one
		if err := db.StartTOTP(secret); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.EnableTOTP("B", 1000, []string{"a1"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := db.StartTOTP("C"); !errors.Is(err, ErrTOTPAlreadyEnabled) {
		t.Fatalf("start with 2FA on = %v, want ErrTOTPAlreadyEnabled", err)
	}
	if u, _, _ := db.GetUser(); !u.TOTPEnabled || u.TOTPSecret != "B" || u.TOTPLastStep != 1000 {
		t.Errorf("a refused start changed the account: %+v", u)
	}
}

// turnOnTOTP sets up 2FA with secret, no step spent and no recovery codes.
func turnOnTOTP(db *DB, secret string) error {
	if err := db.StartTOTP(secret); err != nil {
		return err
	}
	return db.EnableTOTP(secret, 0, nil, time.Now())
}
