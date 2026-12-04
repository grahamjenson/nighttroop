package sitecollections

import (
	"cmp"
	"net/http"
	"slices"
	"time"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/alarmsdb"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/models/sitemodels"
	"nighttroop.t1d.nz/server/components/site_templ/site_data_templ"
	"nighttroop.t1d.nz/utils/apiutils"
)

// AlarmEventsHandler is each state of the alarm and snooze machines of every identity of the site, for its admins to
// look at, from the alarms DB, which keeps them 90 days: the newest first, limit of them after skip, of the newest 1000, each with the name of its identity. It is
// only looked at: the checker and a snooze write the transitions.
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
	ctx, q, siteID, until, limit := r.Context(), siteContext.ControlDB.Alarms.Queries, siteContext.SiteID, time.Now().UnixMilli()+1, int(query.Skip+query.Limit)
	alarmRows, err := db.AlarmTransitions(ctx, q, siteID, 0, until, nil, limit)
	var snoozeRows []*alarmsdb.SnoozeTransition
	if err == nil {
		snoozeRows, err = db.SnoozeTransitions(ctx, q, siteID, 0, until, nil, limit)
	}
	names := map[int64]string{}
	if err == nil {
		var identities []*controldb.SiteIdentity
		identities, err = siteContext.ControlDB.Queries.AllSiteIdentities(ctx, controldb.AllSiteIdentitiesParams{SiteID: siteContext.SiteID})
		for _, identity := range identities {
			names[identity.ID] = identity.Name
		}
	}
	var events []*sitemodels.AlarmEvent
	for _, row := range alarmRows {
		events = append(events, sitemodels.AlarmEventFromAlarmTransition(row, names))
	}
	for _, row := range snoozeRows {
		events = append(events, sitemodels.AlarmEventFromSnoozeTransition(row, names))
	}
	slices.SortStableFunc(events, func(a, b *sitemodels.AlarmEvent) int { return cmp.Compare(b.OccurredAt, a.OccurredAt) })
	events = events[min(int(query.Skip), len(events)):min(limit, len(events))]
	events, herr = apiutils.Searched(events, err, "alarm events", func(event *sitemodels.AlarmEvent) *sitemodels.AlarmEvent { return event })
	if herr != nil {
		writeError(w, r, siteContext.AcceptType, herr)
		return
	}
	WriteResponse(w, r, siteContext, http.StatusOK, events, site_data_templ.AlarmEvents(events, query.Skip, query.Limit), true)
}
