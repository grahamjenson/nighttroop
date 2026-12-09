package db

import (
	"context"
	"fmt"

	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/security"
)

type secretRow = controldb.GetSecretsByKeyPrefixRow

// storedSecrets are the columns that hold a secret encrypted with the server's keys, as GetSecretsByKeyPrefix names them: what
// each is encrypted for, and the query that gives its row the secret encrypted again. A new encrypted column is added
// here and to the queries of key_roll.sql, or a key roll leaves it under the old key.
var storedSecrets = map[string]struct {
	purpose security.Purpose
	move    func(ctx context.Context, q *controldb.Queries, row *secretRow, enc string) (int64, error)
}{
	"control_identities.totp_secret_enc": {security.PurposeTOTP, func(ctx context.Context, q *controldb.Queries, row *secretRow, enc string) (int64, error) {
		return q.MoveControlIdentityTOTP(ctx, controldb.MoveControlIdentityTOTPParams{New: enc, ID: row.RowID, Old: row.Enc})
	}},
	"control_identities.email_enc": {security.PurposeControlEmail, func(ctx context.Context, q *controldb.Queries, row *secretRow, enc string) (int64, error) {
		return q.MoveControlIdentityEmail(ctx, controldb.MoveControlIdentityEmailParams{New: &enc, ID: row.RowID, Old: &row.Enc})
	}},
	"sites.email_enc": {security.PurposeSiteEmail, func(ctx context.Context, q *controldb.Queries, row *secretRow, enc string) (int64, error) {
		return q.MoveSiteEmail(ctx, controldb.MoveSiteEmailParams{New: &enc, SiteID: row.SiteID, Old: &row.Enc})
	}},
	"site_identities.totp_secret_enc": {security.PurposeTOTP, func(ctx context.Context, q *controldb.Queries, row *secretRow, enc string) (int64, error) {
		return q.MoveSiteIdentityTOTP(ctx, controldb.MoveSiteIdentityTOTPParams{New: enc, ID: row.RowID, Old: row.Enc})
	}},
	"push_credentials.secret_enc": {security.PurposePushSecret, func(ctx context.Context, q *controldb.Queries, row *secretRow, enc string) (int64, error) {
		return q.MovePushCredentialSecret(ctx, controldb.MovePushCredentialSecretParams{New: &enc, ID: row.RowID, Old: &row.Enc})
	}},
	"push_registrations.token_enc": {security.PurposePushToken, func(ctx context.Context, q *controldb.Queries, row *secretRow, enc string) (int64, error) {
		return q.MovePushRegistrationToken(ctx, controldb.MovePushRegistrationTokenParams{New: enc, ID: row.RowID, Old: row.Enc})
	}},
	"site_connectors.url_or_username_enc": {security.PurposeConnector, func(ctx context.Context, q *controldb.Queries, row *secretRow, enc string) (int64, error) {
		return q.MoveConnectorURLOrUsername(ctx, controldb.MoveConnectorURLOrUsernameParams{New: &enc, SiteID: row.SiteID, Type: consts.ConnectorType(row.Type), Old: &row.Enc})
	}},
	"site_connectors.password_enc": {security.PurposeConnector, func(ctx context.Context, q *controldb.Queries, row *secretRow, enc string) (int64, error) {
		return q.MoveConnectorPassword(ctx, controldb.MoveConnectorPasswordParams{New: &enc, SiteID: row.SiteID, Type: consts.ConnectorType(row.Type), Old: &row.Enc})
	}},
}

// ReEncryptSecrets encrypts again, with the primary generation's key, each stored secret another generation of keys
// encrypted, and is how many it moved. Each row is moved by itself and stays readable, so it can stop part way and run
// again, and with nothing to move, as while the primary is the same, it changes nothing. unreadable names each secret
// no generation decrypts, as after a KEY_SET_<NAME> was removed too early: it is left as it is, for the key to be put
// back. It names at most 1000.
func (db *ControlDB) ReEncryptSecrets(ctx context.Context) (moved int, unreadable []string, err error) {
	sec := db.ServerConfig.Security
	for {
		rows, err := db.Queries.GetSecretsByKeyPrefix(ctx, controldb.GetSecretsByKeyPrefixParams{Prefix: sec.PrimaryKeyPrefix()})
		if err != nil {
			return moved, nil, err
		}
		movedNow := 0
		unreadable = nil
		for _, row := range rows {
			secret := storedSecrets[row.Kind]
			plaintext, err := sec.DecryptFor(secret.purpose, row.SiteID, row.Enc)
			if err != nil {
				unreadable = append(unreadable, secretName(row))
				continue
			}
			enc, err := sec.EncryptFor(secret.purpose, row.SiteID, plaintext)
			if err != nil {
				return moved, unreadable, err
			}
			n, err := secret.move(ctx, db.Queries, row, enc)
			if err != nil {
				return moved, unreadable, fmt.Errorf("cannot keep %s encrypted again: %w", row.Kind, err)
			}
			movedNow += int(n)
		}
		moved += movedNow
		// A full page has more after it, unless nothing in it moved: then what is left cannot be read, or has changed
		if movedNow == 0 || len(rows) < 1000 {
			return moved, unreadable, nil
		}
	}
}

// secretName names a stored secret by where it is, with none of it
func secretName(row *secretRow) string {
	return fmt.Sprintf("%s (site %q, row %d, connector %q)", row.Kind, row.SiteID, row.RowID, row.Type)
}

// StoredSecretsByGeneration is how many stored secrets each generation of keys the server has encrypted, by its name,
// with those that none of them decrypts under "", as after a KEY_SET_<NAME> was removed too early. It names at most
// 1000 of those. It
// decrypts nothing and moves nothing: it reads how each ciphertext starts, which says the key that made it. The
// primary generation's share of them all is how far the secrets have moved to it.
func (db *ControlDB) StoredSecretsByGeneration(ctx context.Context) (counts map[string]int64, unreadable []string, err error) {
	generationOf := map[string]string{}
	for _, generation := range db.ServerConfig.Security.Generations() {
		for _, prefix := range generation.EncryptionKeyPrefixes() {
			generationOf[prefix] = generation.Name
		}
	}
	rows, err := db.Queries.CountSecretsByKeyPrefix(ctx)
	if err != nil {
		return nil, nil, err
	}
	counts, named := map[string]int64{}, map[string]bool{}
	for _, row := range rows {
		name, has := generationOf[row.Prefix]
		counts[name] += row.Secrets
		// A prefix is named once: the rows of a prefix are those of all its columns
		if has || named[row.Prefix] {
			continue
		}
		named[row.Prefix] = true
		lost, err := db.Queries.GetSecretsByKeyPrefix(ctx, controldb.GetSecretsByKeyPrefixParams{Prefix: row.Prefix, Under: true})
		if err != nil {
			return counts, unreadable, err
		}
		for _, secret := range lost[:min(len(lost), 1000-len(unreadable))] {
			unreadable = append(unreadable, secretName(secret))
		}
	}
	return counts, unreadable, nil
}
