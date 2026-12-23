package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/can"

	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/emaillink"
	"nighttroop.t1d.nz/utils/security"
)

// Site identities and control identities: create one, reset its password or TOTP secret, and change or delete a
// control admin. The new credentials are returned once, as IdentityValues.

// createSiteIdentities makes a new site's first identities, in its transaction; a test makes it fail partway
var createSiteIdentities = (*ControlDB).createSiteDefaultIdentities

func (db *ControlDB) createSiteDefaultIdentities(ctx context.Context, q *controldb.Queries, subdomain string) (*IdentityValues, *IdentityValues, *IdentityValues, error) {
	// Create Default Admin User
	adminIdentity, err := db.CreateSiteIdentity(ctx, q, subdomain, consts.FIRST_ADMIN_NAME, consts.IdentityRoleAdmin, nil)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("Failed to Create Default Admin User:	 %w", err)
	}
	if adminIdentity.TotpSecret == nil {
		return nil, nil, nil, fmt.Errorf("Failed to Create Default Admin User: TOTP Secret is nil")
	}

	// Create Default PWD User (Able to write data on the ns API)

	pwdIdentity, err := db.CreateSiteIdentity(ctx, q, subdomain, consts.FIRST_PWD_NAME, consts.IdentityRoleDevicePWDPhone, nil)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("Failed to Create Default PWD User:	 %w", err)
	}
	if pwdIdentity.NSToken == nil {
		return nil, nil, nil, fmt.Errorf("Failed to Create Default PWD User: NSToken is nil")
	}

	// Create Default Read-Only User
	readOnlyIdentity, err := db.CreateSiteIdentity(ctx, q, subdomain, consts.FIRST_READ_ONLY_NAME, consts.IdentityRoleDeviceRead, nil)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("Failed to Create Default Read-Only User:	 %w", err)
	}
	if readOnlyIdentity.NSToken == nil {
		return nil, nil, nil, fmt.Errorf("Failed to Create Default Read-Only User: NSToken is nil")
	}

	return adminIdentity, pwdIdentity, readOnlyIdentity, nil
}

type IdentityValues struct {
	Password   string
	TotpSecret *string
	NSToken    *string
}

// CreateSiteIdentity makes an identity on the site, with the app it is for when it is a device added for one. It
// writes with q, so a caller can pass the queries of its transaction.
func (db *ControlDB) CreateSiteIdentity(ctx context.Context, q *controldb.Queries, siteID string, name string, role consts.IdentityRole, client *string) (*IdentityValues, error) {
	// The control DB takes any role, so this, the one writer of a role, takes only those the code knows
	if !role.Known() {
		return nil, fmt.Errorf("cannot create an identity with the unknown role %q", role)
	}

	security := db.ServerConfig.Security
	password, hashedPassword, err := security.GeneratePassword()

	if err != nil {
		return nil, fmt.Errorf("cannot generate user password: %w", err)
	}

	var totpSecretPtr *string
	encTOTPSecret := ""
	if can.IdentityMustLoginWithTotp(role, false) {

		totpSecret, encTOTPSecretRet, err := security.TOTPGenerate(siteID)
		if err != nil {
			return nil, fmt.Errorf("cannot generate user TOTP: %w", err)
		}

		totpSecretPtr = &totpSecret
		encTOTPSecret = encTOTPSecretRet
	}

	nsToken, digest, err := db.nightscoutToken(siteID, name, role, password)
	if err != nil {
		return nil, err
	}

	err = q.CreateSiteIdentity(ctx, controldb.CreateSiteIdentityParams{
		SiteID:        siteID,
		Name:          name,
		PasswordHash:  hashedPassword,
		TotpSecretEnc: encTOTPSecret,
		Role:          role,
		Client:        client,

		NightscoutTokenDigest: digest,
	})

	if err != nil {
		return nil, fmt.Errorf("cannot create user identity: %w", err)
	}

	return &IdentityValues{
		Password:   password,
		TotpSecret: totpSecretPtr,
		NSToken:    nsToken,
	}, nil
}

// ResetSiteIdentityPassword gives one of a site's identities a new random password, and a device the Nightscout token
// made from it, recorded as changed by the control or site identity named by. The old password stops working.
func (db *ControlDB) ResetSiteIdentityPassword(ctx context.Context, identity *controldb.SiteIdentity, by string) (*IdentityValues, error) {
	password, hashedPassword, err := db.ServerConfig.Security.GeneratePassword()
	if err != nil {
		return nil, fmt.Errorf("cannot generate user password: %w", err)
	}
	nsToken, digest, err := db.nightscoutToken(identity.SiteID, identity.Name, identity.Role, password)
	if err == nil {
		err = db.deletePasskeys(ctx, identity)
	}
	if err != nil {
		return nil, err
	}
	if _, err := db.Queries.UpdateSiteIdentityPassword(ctx, controldb.UpdateSiteIdentityPasswordParams{PasswordHash: hashedPassword,
		NightscoutTokenDigest: digest, UpdatedByIdentityName: &by, SiteID: identity.SiteID, ID: identity.ID}); err != nil {
		return nil, err
	}
	db.Logs.IdentityCredentialsChangedEvent(ctx, identity.SiteID, identity.Name, "password", by)
	return &IdentityValues{Password: password, NSToken: nsToken}, nil
}

// nightscoutToken is the Nightscout token of an identity that can have one, made from its password, and the
// digest kept to find it by the token's SHA1, see security.NightscoutTokenDigest
func (db *ControlDB) nightscoutToken(siteID, name string, role consts.IdentityRole, password string) (*string, *string, error) {
	if !can.IdentityHaveNightscoutToken(role) {
		return nil, nil, nil
	}
	token, err := db.ServerConfig.Security.CreateNightscoutTokenForIdentity(siteID, name, string(role), password)
	if err != nil {
		return nil, nil, fmt.Errorf("cannot create nightscout token for identity: %w", err)
	}
	digest := security.NightscoutTokenDigest(security.NightscoutTokenSHA1(token))
	return &token, &digest, nil
}

// ResetSiteIdentityTOTP gives one of a site's identities a new TOTP secret, for its authenticator app, recorded as
// changed by the control or site identity named by. Codes from the old secret stop working.
func (db *ControlDB) ResetSiteIdentityTOTP(ctx context.Context, identity *controldb.SiteIdentity, by string) (*IdentityValues, error) {
	totpSecret, encTOTPSecret, err := db.ServerConfig.Security.TOTPGenerate(identity.SiteID)
	if err != nil {
		return nil, fmt.Errorf("cannot generate user TOTP: %w", err)
	}
	if err := db.deletePasskeys(ctx, identity); err != nil {
		return nil, err
	}
	if _, err := db.Queries.UpdateSiteIdentityTOTP(ctx, controldb.UpdateSiteIdentityTOTPParams{TotpSecretEnc: encTOTPSecret,
		UpdatedByIdentityName: &by, SiteID: identity.SiteID, ID: identity.ID}); err != nil {
		return nil, err
	}
	db.Logs.IdentityCredentialsChangedEvent(ctx, identity.SiteID, identity.Name, "totp", by)
	return &IdentityValues{TotpSecret: &totpSecret}, nil
}

// deletePasskeys removes an identity's passkeys before its password or TOTP is reset, as for a lost or taken device,
// so it then signs in only with its new credentials; removed first, a reset that then fails leaves it to add them again
func (db *ControlDB) deletePasskeys(ctx context.Context, identity *controldb.SiteIdentity) error {
	return db.Queries.DeleteSiteIdentityPasskeys(ctx, controldb.DeleteSiteIdentityPasskeysParams{SiteID: identity.SiteID, IdentityID: identity.ID})
}

// CreateControlIdentity makes a control admin, with a new password and TOTP secret shown this once, recorded as made by
// the admin by, or by no one for the first
func (db *ControlDB) CreateControlIdentity(ctx context.Context, name string, role consts.ControlRole, by *controldb.ControlIdentity) (*IdentityValues, error) {
	password, hashedPassword, err := db.ServerConfig.Security.GeneratePassword()
	if err != nil {
		return nil, fmt.Errorf("cannot generate control password: %w", err)
	}
	totpSecret, encTOTPSecret, err := db.ServerConfig.Security.TOTPGenerate("")
	if err != nil {
		return nil, fmt.Errorf("cannot generate control TOTP: %w", err)
	}
	params := controldb.CreateControlIdentityParams{Name: name, PasswordHash: hashedPassword, TotpSecretEnc: encTOTPSecret, Role: role}
	if by != nil {
		params.CreatedByIdentityID, params.CreatedByIdentityName = by.ID, by.Name
	}
	if err := db.Queries.CreateControlIdentity(ctx, params); err != nil {
		return nil, fmt.Errorf("cannot create control identity: %w", err)
	}
	return &IdentityValues{Password: password, TotpSecret: &totpSecret}, nil
}

// ResetControlIdentityPassword gives another control admin a new random password, recorded as changed by the admin by.
// Its passkeys are removed first, as for a lost device, so it signs in only with the new password.
func (db *ControlDB) ResetControlIdentityPassword(ctx context.Context, identity, by *controldb.ControlIdentity) (*IdentityValues, error) {
	password, hashedPassword, err := db.ServerConfig.Security.GeneratePassword()
	if err == nil {
		err = db.Queries.DeleteControlIdentityPasskeys(ctx, controldb.DeleteControlIdentityPasskeysParams{ControlIdentityID: identity.ID})
	}
	if err == nil {
		err = db.Queries.UpdateControlIdentityPassword(ctx, controldb.UpdateControlIdentityPasswordParams{PasswordHash: hashedPassword,
			UpdatedByIdentityID: &by.ID, UpdatedByIdentityName: &by.Name, ID: identity.ID})
	}
	if err != nil {
		return nil, fmt.Errorf("cannot reset the control admin's password: %w", err)
	}
	db.Logs.IdentityCredentialsChangedEvent(ctx, "", identity.Name, "password", by.Name)
	return &IdentityValues{Password: password}, nil
}

// ResetControlIdentityTOTP gives another control admin a new TOTP secret, recorded as changed by the admin by. Its
// passkeys are removed first, as for a lost device, so it signs in only with the new secret.
func (db *ControlDB) ResetControlIdentityTOTP(ctx context.Context, identity, by *controldb.ControlIdentity) (*IdentityValues, error) {
	totpSecret, encTOTPSecret, err := db.ServerConfig.Security.TOTPGenerate("")
	if err == nil {
		err = db.Queries.DeleteControlIdentityPasskeys(ctx, controldb.DeleteControlIdentityPasskeysParams{ControlIdentityID: identity.ID})
	}
	if err == nil {
		err = db.Queries.UpdateControlIdentityTOTP(ctx, controldb.UpdateControlIdentityTOTPParams{TotpSecretEnc: encTOTPSecret,
			UpdatedByIdentityID: &by.ID, UpdatedByIdentityName: &by.Name, ID: identity.ID})
	}
	if err != nil {
		return nil, fmt.Errorf("cannot reset the control admin's TOTP: %w", err)
	}
	db.Logs.IdentityCredentialsChangedEvent(ctx, "", identity.Name, "totp", by.Name)
	return &IdentityValues{TotpSecret: &totpSecret}, nil
}

// ErrLastControlAdmin refuses to delete control's last admin, or make it read only, as then none could manage control
var ErrLastControlAdmin = errors.New("the last admin cannot be deleted or made read only")

// SetControlIdentityRole gives a control admin a role, recorded as changed by the admin by, unless it is the last admin
func (db *ControlDB) SetControlIdentityRole(ctx context.Context, identity *controldb.ControlIdentity, role consts.ControlRole, by *controldb.ControlIdentity) error {
	return lastAdminKept(db.Queries.UpdateControlIdentityRole(ctx, controldb.UpdateControlIdentityRoleParams{Role: role,
		UpdatedByIdentityID: &by.ID, UpdatedByIdentityName: &by.Name, ID: identity.ID}))
}

// DeleteControlIdentity deletes a control admin and its passkeys, unless it is the last admin, and ends its email
// links, which have no owner then
func (db *ControlDB) DeleteControlIdentity(ctx context.Context, identity *controldb.ControlIdentity) error {
	err := lastAdminKept(db.Queries.DeleteControlIdentity(ctx, controldb.DeleteControlIdentityParams{ID: identity.ID}))
	if err == nil {
		err = db.Queries.DeleteControlIdentityPasskeys(ctx, controldb.DeleteControlIdentityPasskeysParams{ControlIdentityID: identity.ID})
	}
	if err == nil && db.emailLinkMachine != nil {
		for _, subject := range []string{emaillink.ControlEmail, emaillink.ControlRecover} {
			err = errors.Join(err, db.EmailLinkEvent(ctx, WorkflowOf{IdentityID: identity.ID, Subject: subject}, "replaced"))
		}
	}
	return err
}

// lastAdminKept is a write to a control admin that changed it, or else ErrLastControlAdmin, as its query keeps the last
// admin as it is
func lastAdminKept(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err == nil && changed == 0 {
		err = ErrLastControlAdmin
	}
	return err
}
