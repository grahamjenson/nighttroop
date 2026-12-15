package nsv1

import (
	"log/slog"
	"net/http"
	"time"

	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/models/controlmodels"
	"nighttroop.t1d.nz/server/nightscoutapi/nsutils"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/httputils"
)

// siteNotice is a notice as a site's apps get it: its message, information or warning, and when it expires
type siteNotice struct {
	ID        int64  `json:"id"`
	Message   string `json:"message"`
	Level     string `json:"level"`
	ExpiresAt int64  `json:"expires_at"`
	CreatedAt int64  `json:"created_at"`
}

// Notices is Nighttroop's GET /api/v1/notices: the notices a control admin wrote for the site, or for every site,
// to be seen in its apps, oldest first, for an app to show its user
func Notices(w http.ResponseWriter, r *http.Request, _ *nsutils.Identity) {
	siteContext := httputils.GetSiteContext(r.Context())
	rows, err := siteContext.ControlDB.Queries.ActiveNotices(r.Context(), controldb.ActiveNoticesParams{Now: time.Now().UnixMilli()})
	if err != nil {
		slog.ErrorContext(r.Context(), "cannot read the notices", "error", err)
		nsutils.WriteError(w, nsutils.ErrInternal)
		return
	}
	notices := []siteNotice{}
	for _, row := range rows {
		if controlmodels.NoticeFor(row, siteContext.SiteModel.ID, controlmodels.NoticeApps) {
			notices = append(notices, siteNotice{ID: row.ID, Message: row.Message, Level: row.Level, ExpiresAt: row.ExpiresAt, CreatedAt: row.CreatedAt})
		}
	}
	apiutils.WriteJSON(w, http.StatusOK, notices)
}
