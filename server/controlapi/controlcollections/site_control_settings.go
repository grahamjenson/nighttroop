package controlcollections

import (
	"cmp"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/a-h/templ"
	"nighttroop.t1d.nz/data/retention"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/models/controlmodels"
	"nighttroop.t1d.nz/server/components/control_templ/control_sites_templ"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/i18n"
)

// controlSettingsOf are the control settings a request sets for a site, as they are stored: its DB size limit, in KB
// as max_db_size_kb or, as the page's form has it, in MB as max_db_size_mb, its hot days, and how many records each of
// its workflows keeps. One that is null, empty or not sent is not set, so the site has the server's default again. One outside its bounds is refused.
func controlSettingsOf(r *http.Request, controlContext *httputils.ControlContext, site *controlmodels.Site) (controldb.ControlSettings, *apiutils.HTTPError) {
	set, herr := apiutils.ExtractModelFromRequest[controldb.ControlSettings](httputils.GetContentType(r), r)
	if herr != nil {
		return controldb.ControlSettings{}, herr
	}
	if mb, err := strconv.ParseFloat(r.Form.Get("max_db_size_mb"), 64); err == nil {
		set.MaxDbSizeKb = new(int64(math.Round(mb * 1024)))
	}
	switch set.Validate() {
	case controldb.ErrMaxDBSizeKB:
		herr = apiutils.ErrBadBodyWithHint(i18n.NewError("errors.control.max_db_size", i18n.Data{"Min": controldb.MinMaxDBSizeKB / 1024, "Max": controldb.MaxMaxDBSizeKB / 1024}))
	case controldb.ErrRetentionHotDays:
		herr = apiutils.ErrBadBodyWithHint(i18n.NewError("errors.control.retention_hot_days", i18n.Data{"Min": retention.MinHotDays, "Max": controldb.MaxRetentionHotDays}))
	case controldb.ErrMaxWorkflowRecords:
		herr = apiutils.ErrBadBodyWithHint(i18n.NewError("errors.control.max_workflow_records", i18n.Data{"Min": controldb.MinMaxWorkflowRecords, "Max": controldb.MaxMaxWorkflowRecords}))
	}
	return set.ReplacingAt(site.ControlSettings, time.Now(), controlContext.ControlDB.ServerConfig), herr
}

// ConfirmControlSettingsHandler changes nothing: it checks the control settings a request sets for the site in the URL
// and answers with what asks the admin to confirm them, with a warning for each change that deletes rows or records,
// grows the site's DB or the workflow DB, or puts the site over its limit. Only admins can.
func (s *SitesCollection) ConfirmControlSettingsHandler(w http.ResponseWriter, r *http.Request) {
	var set controldb.ControlSettings
	s.siteAction(w, r, func(site *controlmodels.Site) templ.Component {
		return control_sites_templ.ControlSettingsConfirm(site, set)
	},
		func(controlContext *httputils.ControlContext, site *controlmodels.Site) (herr *apiutils.HTTPError) {
			set, herr = controlSettingsOf(r, controlContext, site)
			return herr
		})
}

// ControlSettingsHandler replaces the control settings of the site in the URL, of any state but deleted, and records
// a "Control settings set" event with the admin and the settings before and after. Only admins can: no route
// of a site writes them.
func (s *SitesCollection) ControlSettingsHandler(w http.ResponseWriter, r *http.Request) {
	s.siteAction(w, r, control_sites_templ.ControlSettingsSaved, func(controlContext *httputils.ControlContext, site *controlmodels.Site) *apiutils.HTTPError {
		set, herr := controlSettingsOf(r, controlContext, site)
		if herr != nil {
			return herr
		}
		found, err := controlContext.ControlDB.SetSiteControlSettings(r.Context(), site.ID, set.Stored())
		if herr := apiutils.ErrorFor(err, s.GetName()); herr != nil || !found {
			return cmp.Or(herr, apiutils.ErrNotFound)
		}
		controlContext.ControlDB.Logs.SiteControlSettingsChangedEvent(r.Context(), site.ID, controlContext.IdentityModel.Name, site.ControlSettings.Stored(), set.Stored())
		return nil
	})
}
