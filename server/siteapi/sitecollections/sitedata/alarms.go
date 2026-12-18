package sitedata

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/a-h/templ"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/events"
	"nighttroop.t1d.nz/models/sitemodels"
	"nighttroop.t1d.nz/server/components/site_templ"
	"nighttroop.t1d.nz/server/siteapi/siteapiutils"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/httputils"
)

// AlarmsCollection is the signed in identity's alarms that are not inactive, from its open alarming workflow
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

// Watches is whether a change is to the identity's alarms: its alarming workflow moving one, or snoozing one. The
// stream sends an identity only its own.
func (s *AlarmsCollection) Watches(event events.Event, _ *httputils.SiteContext) bool {
	switch event.Model.(type) {
	case *db.IdentityAlarm:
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

// ruleVars are the names of the settings of each alarm's rule that its banner says: its threshold, and its minutes
var ruleVars = map[alarms.Type][2]string{
	alarms.UrgentLow: {"urgent_low", ""}, alarms.Low: {"low", "low_minutes"}, alarms.PredictedLow: {"low", "predict_minutes"},
	alarms.UrgentHigh: {"urgent_high", ""}, alarms.High: {"high", "high_minutes"}, alarms.FastRise: {"rise", "rise_minutes"},
	alarms.FastDrop: {"drop", "drop_minutes"}, alarms.NoData: {"", "no_data_minutes"}, alarms.DeviceBattery: {"percent", "battery_minutes"},
}

// ToModel is the alarm, not alerting once it is snoozed, with when it became active and its rule's settings: its
// glucose in the settings' units, as a rise's or drop's change is also
func (s *AlarmsCollection) ToModel(row *db.IdentityAlarm, siteContext *httputils.SiteContext) *sitemodels.SiteAlarm {
	model := &sitemodels.SiteAlarm{ID: string(row.Type), Urgent: row.Type.Level() == alarms.Urgent, Active: row.State != alarms.Inactive,
		Alerting: row.State == alarms.Alerting && row.SnoozedUntil == nil, SnoozedUntil: row.SnoozedUntil}
	if row.ActiveSince > 0 {
		model.ActiveSince = new(row.ActiveSince)
	}
	names := ruleVars[row.Type]
	if threshold, ok := row.Vars[names[0]].(float64); ok {
		if row.Type != alarms.DeviceBattery && siteContext != nil {
			units := siteContext.GetSettings().GetUnits()
			threshold = units.FromMGDL(threshold)
		}
		model.Threshold = &threshold
	}
	if minutes, ok := row.Vars[names[1]].(float64); ok {
		model.Minutes = new(int64(minutes))
	}
	return model
}

func (s *AlarmsCollection) SearchRows(ctx context.Context, collectionTx *siteapiutils.CollectionTx, _ *apiutils.Query, siteContext *httputils.SiteContext) ([]*db.IdentityAlarm, error) {
	return siteContext.ControlDB.IdentityAlarms(ctx, siteContext.SiteID, siteContext.IdentityModel.ID, false, time.Now().UnixMilli())
}

func (s *AlarmsCollection) SearchHTMXResponse(models []*sitemodels.SiteAlarm, query *apiutils.Query) templ.Component {
	return site_templ.AlarmBanner(models)
}

// DeleteRow snoozes the alarm for 30 minutes, as a soft delete (see Snooze)
func (s *AlarmsCollection) DeleteRow(ctx context.Context, collectionTx *siteapiutils.CollectionTx, id string, siteContext *httputils.SiteContext) error {
	until, err := s.Snooze(ctx, siteContext, id, snoozeFor)
	if err != nil {
		return err
	}
	collectionTx.OnCommit(func() {
		siteContext.ControlDB.Logs.AlarmSnoozedEvent(context.WithoutCancel(ctx), siteContext.SiteID, siteContext.IdentityModel.ID, []string{id}, until, "site")
	})
	return nil
}

// Snooze snoozes the identity's alarm for length, and is when the snooze ends, in ms: the identity's alarming workflow
// snoozes it, so it stops alerting at once, and tells the identity's other clients. The snooze is in the workflow DB,
// so it is its own transaction. Too many snoozes in a day are refused.
func (s *AlarmsCollection) Snooze(ctx context.Context, siteContext *httputils.SiteContext, id string, length time.Duration) (int64, error) {
	now := time.Now()
	err := siteContext.ControlDB.SnoozeAlarms(ctx, siteContext.SiteID, siteContext.IdentityModel.ID, []alarms.Type{alarms.Type(id)}, now.UnixMilli(), now.Add(length).UnixMilli(), alarms.BySite, false)
	if errors.Is(err, db.ErrTooManySnoozes) {
		return 0, apiutils.ErrRateLimitExceeded(3600)
	}
	return now.Add(length).UnixMilli(), err
}

// DeleteHTMXResponse is the alarm's row in the banner, snoozed until the snooze DeleteRow gave it ends
func (s *AlarmsCollection) DeleteHTMXResponse(model *sitemodels.SiteAlarm) templ.Component {
	return site_templ.AlarmRow(Snoozed(model, time.Now().Add(snoozeFor).UnixMilli()))
}

// Snoozed is the alarm snoozed until until, in ms: not alerting, but as active as it was
func Snoozed(model *sitemodels.SiteAlarm, until int64) *sitemodels.SiteAlarm {
	snoozed := *model
	snoozed.Alerting, snoozed.SnoozedUntil = false, &until
	return &snoozed
}
