package sitecollections

import (
	"net/http"
	"time"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/models/sitemodels"
	"nighttroop.t1d.nz/server/components/site_templ/site_data_templ"
	"nighttroop.t1d.nz/utils/apiutils"
)

// AlarmEventsHandler is what happened to the alarms of every identity of the site, for its admins to look at: the
// newest first, limit of them after skip, of the newest 1000, each with the name of its identity. It is only looked
// at: the alarm check, a snooze and a push write the events.
func AlarmEventsHandler(w http.ResponseWriter, r *http.Request) {
	siteContext := coldStorageAdmin(w, r)
	if siteContext == nil {
		return
	}
	query, herr := apiutils.QueryFromParams(r.URL.Query())
	if herr != nil {
		writeError(w, r, siteContext.AcceptType, herr)
		return
	}
	rows, err := db.AlarmEvents(r.Context(), siteContext.SiteDB.Queries(), 0, time.Now().UnixMilli()+1, nil, int(query.Skip+query.Limit))
	rows = rows[min(int(query.Skip), len(rows)):]
	names := map[int64]string{}
	if err == nil {
		var identities []*controldb.SiteIdentity
		identities, err = siteContext.ControlDB.Queries.AllSiteIdentities(r.Context(), controldb.AllSiteIdentitiesParams{SiteID: siteContext.SiteID})
		for _, identity := range identities {
			names[identity.ID] = identity.Name
		}
	}
	events, herr := apiutils.Searched(rows, err, "alarm events", func(row *sitedb.AlarmEvent) *sitemodels.AlarmEvent { return sitemodels.AlarmEventFromDB(row, names) })
	if herr != nil {
		writeError(w, r, siteContext.AcceptType, herr)
		return
	}
	WriteResponse(w, r, siteContext, http.StatusOK, events, site_data_templ.AlarmEvents(events, query.Skip, query.Limit), true)
}
