package emaillink_test

import (
	"os"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/grahamjenson/nighttroop/modules/statemachine"
	"nighttroop.t1d.nz/utils/emaillink"
)

// An email's state is from its row: none, given and not verified, or verified. Only a verified email is sent emails,
// and only one not verified is verified by its link.
func TestAnEmailsState(t *testing.T) {
	enc, at := new("enc"), new(int64(1))
	assert.Equal(t, "none", emaillink.EmailState(nil, nil))
	assert.Equal(t, emaillink.Emails.Start, emaillink.EmailState(nil, nil), "a new site has no email")
	assert.Equal(t, "unverified", emaillink.EmailState(enc, nil))
	assert.Equal(t, "verified", emaillink.EmailState(enc, at))
	assert.False(t, emaillink.Verified(nil, nil))
	assert.False(t, emaillink.Verified(enc, nil))
	assert.True(t, emaillink.Verified(enc, at))

	assert.NoError(t, emaillink.Emails.Can("unverified", "verify"))
	assert.ErrorIs(t, emaillink.Emails.Can("verified", "verify"), statemachine.ErrNotAllowed)
	assert.ErrorIs(t, emaillink.Emails.Can("none", "verify"), statemachine.ErrNotAllowed)
}

// Each query that writes an owner's email is a move of the email's state machine: one that gives or removes the email
// makes it not verified (give, remove), and one that verifies it is only of the email the link was sent to (verify)
func TestTheEmailQueriesAreItsMoves(t *testing.T) {
	for _, file := range []string{"sites.sql", "control_identities.sql"} {
		queries, err := os.ReadFile("../../data/sql/controldb/queries/" + file)
		assert.NoError(t, err)
		writes := regexp.MustCompile(`(?m)^UPDATE \w+ SET [^;]*email_(?:enc|verified_at) = [^;]*;`).FindAll(queries, -1)
		assert.Len(t, writes, 2, file)
		for _, write := range writes {
			gives := regexp.MustCompile(`email_enc = sqlc\.narg\('EmailEnc'\), email_verified_at = NULL`).Match(write)
			verifies := regexp.MustCompile(`email_verified_at = CAST[^;]*AND email_enc = sqlc\.arg\('EmailEnc'\)`).Match(write)
			assert.True(t, gives != verifies, "%s: %s gives or removes, or verifies", file, write)
		}
	}
}
