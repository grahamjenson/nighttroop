package httputils

import (
	"log/slog"
	"net/url"

	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/consts"
)

// ReportLink is the link that opens the site's printable report as identity, a clinician, with no sign in, or nil for
// another role. It is made as the clinician's credentials are shown, when it is created and when its password is
// reset, which stops the links made before. identity is as it is after that.
func ReportLink(siteContext *SiteContext, identity *controldb.SiteIdentity) *string {
	if identity.Role != consts.IdentityRoleClinician {
		return nil
	}
	token, err := siteContext.Config.Security.GenerateReportJWTToken(siteContext.SiteID, identity.Name, identity.CredentialsChangedAt)
	if err != nil {
		slog.Error("cannot make a clinician's report link", "error", err)
		return nil
	}
	link := siteContext.SiteDB.URL() + "/report?token=" + url.QueryEscape(token)
	return &link
}
