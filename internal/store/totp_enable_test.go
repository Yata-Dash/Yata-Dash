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
	if err := db.SetTOTPSecret("PENDING", false); err != nil {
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
	if err := db.SetTOTPSecret("PENDING", false); err != nil {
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
