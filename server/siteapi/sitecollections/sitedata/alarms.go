package sitedata

import (
	"context"
	"log/slog"
	"time"

	"github.com/a-h/templ"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/livedb"
	"nighttroop.t1d.nz/models/sitemodels"
	"nighttroop.t1d.nz/server/components/site_templ"
	"nighttroop.t1d.nz/server/siteapi/siteapiutils"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/httputils"
)

// AlarmsCollection is the signed in identity's active alarms, which the alarm checker keeps in the live DB. Deleting
// one snoozes it for the identity alone: it stays active, but stops alerting.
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

func (s *AlarmsCollection) GetRow(ctx context.Context, collectionTx *siteapiutils.CollectionTx, id string, siteContext *httputils.SiteContext) (*livedb.Alarm, error) {
	return collectionTx.Live().GetIdentityAlarm(ctx, livedb.GetIdentityAlarmParams{SiteID: siteContext.SiteID, IdentityID: siteContext.IdentityModel.ID, Type: alarms.Type(id)})
}

// ToModel is the alarm, not alerting once it is snoozed, before the checker next checks it
func (s *AlarmsCollection) ToModel(row *livedb.Alarm, _ *httputils.SiteContext) *sitemodels.SiteAlarm {
	now := time.Now().UnixMilli()
	model := &sitemodels.SiteAlarm{ID: string(row.Type), Urgent: row.Type.Level() == alarms.Urgent, Active: row.ActiveSince != 0,
		Alerting: row.Alerting && now >= row.SnoozedUntil}
	if now < row.SnoozedUntil {
		model.SnoozedUntil = new(row.SnoozedUntil)
	}
	return model
}

func (s *AlarmsCollection) SearchRows(ctx context.Context, collectionTx *siteapiutils.CollectionTx, query *apiutils.Query, siteContext *httputils.SiteContext) ([]*livedb.Alarm, error) {
	return collectionTx.Live().IdentityAlarms(ctx, livedb.IdentityAlarmsParams{SiteID: siteContext.SiteID, IdentityID: siteContext.IdentityModel.ID})
}

func (s *AlarmsCollection) SearchHTMXResponse(models []*sitemodels.SiteAlarm, query *apiutils.Query) templ.Component {
	return site_templ.AlarmBanner(models)
}

// DeleteRow snoozes the alarm for 30 minutes, as a soft delete: it stops alerting at once, and the checker stops it
// alerting to the identity's other clients on its next check. The snooze is recorded in the site's alarm events.
// See docs/alarms.md#snooze
func (s *AlarmsCollection) DeleteRow(ctx context.Context, collectionTx *siteapiutils.CollectionTx, id string, siteContext *httputils.SiteContext) error {
	snooze := livedb.SnoozeAlarmParams{SiteID: siteContext.SiteID, IdentityID: siteContext.IdentityModel.ID, Type: alarms.Type(id), Until: time.Now().Add(snoozeFor).UnixMilli()}
	if err := collectionTx.Live().SnoozeAlarm(ctx, snooze); err != nil {
		return err
	}
	siteContext.ControlDB.Logs.AlarmSnoozedEvent(ctx, snooze.SiteID, snooze.IdentityID, []string{id}, snooze.Until, "site")
	if q, err := collectionTx.Site(); err != nil {
		slog.ErrorContext(ctx, "cannot record alarm snooze", "error", err)
	} else {
		db.RecordAlarmSnoozes(ctx, q, snooze.IdentityID, []string{id}, snooze.Until)
	}
	return nil
}

// DeleteHTMXResponse is the alarm's row in the banner, snoozed until the snooze DeleteRow gave it ends
func (s *AlarmsCollection) DeleteHTMXResponse(model *sitemodels.SiteAlarm) templ.Component {
	return site_templ.AlarmRow(&sitemodels.SiteAlarm{ID: model.ID, Urgent: model.Urgent, SnoozedUntil: new(time.Now().Add(snoozeFor).UnixMilli())})
}
