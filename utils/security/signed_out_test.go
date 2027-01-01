package security_test

import (
	"strconv"
	"testing"
	"time"

	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/security"
)

// A JWT signed out is refused from then, after it was verified and remembered too, while another JWT of the same
// identity, and the same JWT of a control admin, still verify
func TestSignedOutJWTIsRefused(t *testing.T) {
	cfg := security.NewSecurityConfig("", consts.Test, "localhost", false)
	signedOut, _, _ := cfg.GenerateUserJWTToken("site-a", "admin", "admin", 0)
	time.Sleep(2 * time.Millisecond)
	other, _, _ := cfg.GenerateUserJWTToken("site-a", "admin", "admin", 0)
	control, _, _ := cfg.GenerateControlJWTToken("admin", "admin", 0)
	time.Sleep(2 * time.Millisecond)
	controlOther, _, _ := cfg.GenerateControlJWTToken("admin", "admin", 0)
	if _, _, _, _, err := cfg.VerifyUserJWTToken(signedOut); err != nil {
		t.Fatalf("the JWT did not verify before its sign out: %v", err)
	}

	cfg.SignOut("site-a", signedOut)
	cfg.SignOut("", control)

	if _, _, _, _, err := cfg.VerifyUserJWTToken(signedOut); err == nil {
		t.Error("a JWT signed out still verified")
	}
	if _, _, _, _, err := cfg.VerifyUserJWTToken(other); err != nil {
		t.Errorf("another JWT of the identity was refused: %v", err)
	}
	if _, _, _, err := cfg.VerifyControlJWTToken(control); err == nil {
		t.Error("a control JWT signed out still verified")
	}
	if _, _, _, err := cfg.VerifyControlJWTToken(controlOther); err != nil {
		t.Errorf("another control JWT of the admin was refused: %v", err)
	}
}

// A site that signs out many JWTs drops only its own oldest, so it cannot bring back another site's
func TestSignedOutJWTsOfOneSiteKeepAnotherSites(t *testing.T) {
	cfg := security.NewSecurityConfig("", consts.Test, "localhost", false)
	victim, _, _ := cfg.GenerateUserJWTToken("site-a", "admin", "admin", 0)
	cfg.SignOut("site-a", victim)
	for i := range 1000 {
		cfg.SignOut("site-b", "jwt "+strconv.Itoa(i))
	}
	if _, _, _, _, err := cfg.VerifyUserJWTToken(victim); err == nil {
		t.Error("another site's sign outs brought back a JWT signed out")
	}
}
