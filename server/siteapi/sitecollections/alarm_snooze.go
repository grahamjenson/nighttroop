package sitecollections

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"nighttroop.t1d.nz/models/sitemodels"
	"nighttroop.t1d.nz/server/components/site_templ"
	"nighttroop.t1d.nz/server/siteapi/siteapiutils"
	"nighttroop.t1d.nz/server/siteapi/sitecollections/sitedata"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/can"
	"nighttroop.t1d.nz/utils/i18n"
)

// SnoozeAlarmHandler snoozes one of the signed in identity's alarms for minutes, one of sitemodels.SnoozeMinutes, from
// the banner's form or JSON, and an urgent one for at most sitemodels.UrgentSnoozeMinutes. It answers with the alarm
// snoozed: the banner's row, or the model.
func SnoozeAlarmHandler(w http.ResponseWriter, r *http.Request) {
	siteContext := SiteContextFor(w, r, "alarms", can.ActionDelete)
	if siteContext == nil {
		return
	}
	asked := sitemodels.SnoozeAlarm{}
	if minutes := r.FormValue("minutes"); minutes != "" {
		asked.Minutes, _ = strconv.ParseInt(minutes, 10, 64)
	} else {
		_ = json.NewDecoder(r.Body).Decode(&asked)
	}
	collection, tx := &sitedata.AlarmsCollection{}, siteapiutils.NewReadCollectionTx(r.Context(), siteContext)
	defer tx.Rollback()
	row, err := collection.GetRow(r.Context(), tx, chi.URLParam(r, "id"), siteContext)
	if herr := apiutils.ErrorFor(err, collection.GetName()); herr != nil {
		writeError(w, r, siteContext.AcceptType, herr)
		return
	}
	alarm := collection.ToModel(row, siteContext)
	if !slices.Contains(sitemodels.SnoozeMinutes, asked.Minutes) || (alarm.Urgent && asked.Minutes > sitemodels.UrgentSnoozeMinutes) {
		writeError(w, r, siteContext.AcceptType, apiutils.ErrConstraintCheckFailedWithHint(i18n.NewError("errors.data.snooze_minutes")))
		return
	}
	until, err := collection.Snooze(r.Context(), siteContext, alarm.ID, time.Duration(asked.Minutes)*time.Minute)
	if herr := apiutils.ErrorFor(err, collection.GetName()); herr != nil {
		writeError(w, r, siteContext.AcceptType, herr)
		return
	}
	siteContext.ControlDB.Logs.AlarmSnoozedEvent(r.Context(), siteContext.SiteID, siteContext.IdentityModel.ID, []string{alarm.ID}, until, "site")
	snoozed := sitedata.Snoozed(alarm, until)
	WriteResponse(w, r, siteContext, http.StatusOK, snoozed, site_templ.AlarmRow(snoozed), false)
}
