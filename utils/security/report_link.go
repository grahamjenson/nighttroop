package security

import (
	"fmt"

	"github.com/tink-crypto/tink-go/v2/jwt"
)

// ReportAudience is a link a site's admin gives a clinician, to open the site's printable report with no sign in
var ReportAudience = "report"

// GenerateReportJWTToken is a report link token for the site's clinician, whose credentials last changed at
// credentialsChangedAt. It does not expire: the site refuses it once the clinician's credentials change, or the
// clinician is disabled or deleted.
func (config *SecurityConfig) GenerateReportJWTToken(subdomain, identityName string, credentialsChangedAt int64) (string, error) {
	token, _, err := config.signJWT(identityName, subdomain, ReportAudience, 0, credentialsChangedAt, map[string]any{})
	return token, err
}

// VerifyReportJWTToken is the clinician a report link token for the site is for, and when it was issued in
// milliseconds, refusing one for another site
func (config *SecurityConfig) VerifyReportJWTToken(tokenStr, subdomain string) (string, int64, error) {
	validator, err := jwt.NewValidator(&jwt.ValidatorOpts{ExpectedAudience: &ReportAudience, ExpectIssuedInThePast: true,
		AllowMissingExpiration: true, IgnoreIssuer: true})
	if err != nil {
		return "", 0, err
	}
	verified, err := config.keys.Load().jwtMac.VerifyMACAndDecode(tokenStr, validator)
	if err != nil {
		return "", 0, err
	}
	if issuer, err := verified.Issuer(); err != nil || issuer != subdomain {
		return "", 0, fmt.Errorf("the link is for a different site")
	}
	name, err := verified.Subject()
	if err != nil {
		return "", 0, err
	}
	issuedAtMs, err := verified.NumberClaim(IssuedAtMsClaim)
	return name, int64(issuedAtMs), err
}
