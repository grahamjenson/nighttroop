package alarmsdb_test

import (
	"strconv"
	"testing"
	"time"

	"nighttroop.t1d.nz/data/sql/alarmsdb"
	"nighttroop.t1d.nz/utils/testutils"
)

// Only the checker and a snooze write the alarm tables, each for one site, so their limits refuse what no machine
// writes, such as a site ID longer than a site's. A control admin writes the site banners. Each column's least and most are written, and just past them.
func TestAlarmsLimits(t *testing.T) {
	_, controlDB := testutils.NewControlDB(t)
	q, now, id := controlDB.Alarms.Queries, time.Now().UnixMilli(), strconv.Itoa
	testutils.CheckColumnLimits(t, alarmsdb.ColumnLimits, map[string]testutils.LimitRecipe{
		"alarm_transitions": testutils.Recipe(func(i int) alarmsdb.CreateAlarmTransitionParams {
			return alarmsdb.CreateAlarmTransitionParams{ID: id(i), SiteID: "site", IdentityID: 1, AlarmType: "low", State: "alerting", Reason: "rule", OccurredAt: now}
		}, q.CreateAlarmTransition, "EndedAt", "PushNotificationAt"),
		"snooze_transitions": testutils.Recipe(func(i int) alarmsdb.CreateSnoozeTransitionParams {
			return alarmsdb.CreateSnoozeTransitionParams{ID: id(i), SiteID: "site", IdentityID: 1, AlarmType: "low", State: "snoozed", Reason: "site", OccurredAt: now}
		}, q.CreateSnoozeTransition, "EndedAt"),
		"alarms": testutils.Recipe(func(i int) alarmsdb.UpsertAlarmParams {
			return alarmsdb.UpsertAlarmParams{SiteID: "site", IdentityID: int64(i), AlarmType: "low", State: "alerting", TransitionID: id(i)}
		}, q.UpsertAlarm),
		"snoozes": testutils.Recipe(func(i int) alarmsdb.UpsertSnoozeParams {
			return alarmsdb.UpsertSnoozeParams{SiteID: "site", IdentityID: int64(i), AlarmType: "low", State: "snoozed", TransitionID: id(i)}
		}, q.UpsertSnooze),
		"site_banners": testutils.Recipe(func(i int) alarmsdb.CreateSiteBannerParams {
			return alarmsdb.CreateSiteBannerParams{Message: id(i), Level: "info", SiteIdsJson: "[]", ExpiresAt: 1, CreatedByIdentityName: "admin"}
		}, testutils.NoResult(q.CreateSiteBanner)),
	})
}
