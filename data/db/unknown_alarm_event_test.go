package db_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/testutils"
)

// The site DB takes any kind of alarm event and any alarm type, so the code is what stops one it does not know. An
// event is not recorded with one: not by the one function that writes an event. And a row that has a kind the code
// does not know all the same, as one a later version of the server wrote, is not given with the site's alarm events,
// so no page or report counts it as an alarm, a snooze or a push.
func TestAnAlarmEventOfAKindTheCodeDoesNotKnow(t *testing.T) {
	_, _, site := testutils.NewControlDBWithSite(t)
	q, ctx, now := site.SiteDB.Queries(), t.Context(), time.Now().UnixMilli()
	event := func(alarm, kind string) sitedb.CreateAlarmEventParams {
		return sitedb.CreateAlarmEventParams{IdentityID: 1, AlarmType: alarm, Kind: kind, OccurredAt: now}
	}
	read := func() []string {
		events, err := db.AlarmEvents(ctx, q, now-1000, now+1000, nil, 100)
		require.NoError(t, err)
		kinds := []string{}
		for _, event := range events {
			kinds = append(kinds, event.AlarmType+" "+event.Kind)
		}
		return kinds
	}

	require.ErrorContains(t, db.RecordAlarmEvent(ctx, q, event("low", "escalated"), nil), `unknown kind "escalated"`)
	require.ErrorContains(t, db.RecordAlarmEvent(ctx, q, event("ketones", db.AlarmActive), nil), `alarm "ketones"`)
	// A snooze of an alarm the code does not know records nothing
	db.RecordAlarmSnoozes(ctx, q, 1, []string{"ketones"}, now+60000)
	require.Empty(t, read(), "no event was stored")
	for _, alarm := range alarms.Types {
		for _, kind := range db.AlarmEventKinds {
			require.NoError(t, db.RecordAlarmEvent(ctx, q, event(string(alarm), kind), nil), string(alarm)+" "+kind)
		}
	}
	require.Len(t, read(), len(alarms.Types)*len(db.AlarmEventKinds))

	// A row with the kind, written past it: the DB keeps it, and refuses only none or one too long
	later := event("low", "escalated")
	later.ID = "later"
	require.NoError(t, q.CreateAlarmEvent(ctx, later))
	for i, kind := range []string{"", strings.Repeat("k", 33)} {
		bad := event("low", kind)
		bad.ID = []string{"none", "long"}[i]
		require.Error(t, q.CreateAlarmEvent(ctx, bad))
	}
	require.NotContains(t, read(), "low escalated")
	require.Len(t, read(), len(alarms.Types)*len(db.AlarmEventKinds))
}
