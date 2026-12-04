package sitedata

import (
	"context"
	"database/sql"
	"time"

	"github.com/a-h/templ"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/events"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/models/sitemodels"
	"nighttroop.t1d.nz/server/components/site_templ"
	"nighttroop.t1d.nz/server/siteapi/siteapiutils"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/httputils"
)

// AlarmsCollection is the signed in identity's alarms that are not inactive, from their machines in the site DB
// (docs/alarms.md). Deleting one snoozes it for the identity alone: it stays active, but stops alerting.
type AlarmsCollection struct{}

// snoozeFor is how long deleting an alarm snoozes it, Nightscout's shortest
const snoozeFor = 30 * time.Minute

func (s *AlarmsCollection) GetName() string {
	return "alarms"
}

// GetRoute is where the collection is in its URL
func (s *AlarmsCollection) GetRoute() string {
	return "alarms"
}

// Watches is whether a change is to the identity's alarms: the checker moving one, as the model, or the identity
// snoozing one, which stops it alerting before the checker moves it. The stream sends an identity only its own.
func (s *AlarmsCollection) Watches(event events.Event, _ *httputils.SiteContext) bool {
	switch event.Model.(type) {
	case *db.IdentityAlarm, *sitedb.Snooze:
		return true
	}
	return false
}

func (s *AlarmsCollection) GetRow(ctx context.Context, collectionTx *siteapiutils.CollectionTx, id string, siteContext *httputils.SiteContext) (*db.IdentityAlarm, error) {
	rows, err := s.SearchRows(ctx, collectionTx, nil, siteContext)
	for _, row := range rows {
		if string(row.Type) == id {
			return row, nil
		}
	}
	if err == nil {
		err = sql.ErrNoRows
	}
	return nil, err
}

// ToModel is the alarm, not alerting once it is snoozed, before the checker moves it to snoozed
func (s *AlarmsCollection) ToModel(row *db.IdentityAlarm, _ *httputils.SiteContext) *sitemodels.SiteAlarm {
	return &sitemodels.SiteAlarm{ID: string(row.Type), Urgent: row.Type.Level() == alarms.Urgent, Active: row.State != alarms.Inactive,
		Alerting: row.State == alarms.Alerting && row.SnoozedUntil == nil, SnoozedUntil: row.SnoozedUntil}
}

func (s *AlarmsCollection) SearchRows(ctx context.Context, collectionTx *siteapiutils.CollectionTx, _ *apiutils.Query, siteContext *httputils.SiteContext) ([]*db.IdentityAlarm, error) {
	q, err := collectionTx.Site()
	if err != nil {
		return nil, err
	}
	return db.IdentityAlarms(ctx, q, siteContext.IdentityModel.ID, false, time.Now().UnixMilli())
}

func (s *AlarmsCollection) SearchHTMXResponse(models []*sitemodels.SiteAlarm, query *apiutils.Query) templ.Component {
	return site_templ.AlarmBanner(models)
}

// DeleteRow snoozes the alarm for 30 minutes, as a soft delete: its snooze machine goes to snoozed, so it stops
// alerting at once, and the snooze's event has the checker move the alarm to snoozed for the identity's other clients.
func (s *AlarmsCollection) DeleteRow(ctx context.Context, collectionTx *siteapiutils.CollectionTx, id string, siteContext *httputils.SiteContext) error {
	q, err := collectionTx.Site()
	if err != nil {
		return err
	}
	now, identityID := time.Now(), siteContext.IdentityModel.ID
	snoozed, err := db.SnoozeAlarms(ctx, q, identityID, []alarms.Type{alarms.Type(id)}, now.UnixMilli(), now.Add(snoozeFor).UnixMilli(), alarms.BySite)
	if err != nil {
		return err
	}
	for _, row := range snoozed {
		collectionTx.ReportChange(events.Updated, row, nil)
	}
	collectionTx.OnCommit(func() {
		siteContext.ControlDB.Logs.AlarmSnoozedEvent(context.WithoutCancel(ctx), siteContext.SiteID, identityID, []string{id}, now.Add(snoozeFor).UnixMilli(), "site")
	})
	return nil
}

// DeleteHTMXResponse is the alarm's row in the banner, snoozed until the snooze DeleteRow gave it ends
func (s *AlarmsCollection) DeleteHTMXResponse(model *sitemodels.SiteAlarm) templ.Component {
	return site_templ.AlarmRow(&sitemodels.SiteAlarm{ID: model.ID, Urgent: model.Urgent, SnoozedUntil: new(time.Now().Add(snoozeFor).UnixMilli())})
}
