package emaillink

import (
	_ "embed"

	"github.com/grahamjenson/nighttroop/modules/statemachine"
)

//go:embed email_states.yaml
var emailStatesYML []byte

// Emails are the states of an owner's email and the moves between them (email_states.yaml). Code that asks if an
// email is verified, or verifies one, asks Emails, not its row's columns.
var Emails = statemachine.MustLoad(emailStatesYML)

// EmailState is the state of an owner's email from its row: its email, encrypted, and when it was verified
func EmailState(emailEnc *string, verifiedAt *int64) string {
	switch {
	case emailEnc == nil:
		return "none"
	case verifiedAt == nil:
		return "unverified"
	}
	return "verified"
}

// Verified is whether an owner's email, from its row, is verified, so it is sent emails about its site, and a password
// to recover
func Verified(emailEnc *string, verifiedAt *int64) bool {
	return Emails.Has(EmailState(emailEnc, verifiedAt), "verified")
}
