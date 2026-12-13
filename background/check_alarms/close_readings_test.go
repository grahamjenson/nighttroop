package check_alarms

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/events"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/settings"
)

// readingFrom adds a reading that an identity wrote at the rig's time, as reading does
func (r *rig) readingFrom(identity string, mgdl float64) {
	row, err := r.db.CreateGlucoseReading(context.Background(), sitedb.CreateGlucoseReadingParams{
		ID: fmt.Sprint(identity, r.now.UnixMilli()), Mgdl: mgdl, ReadingType: "sgv", OccurredAt: r.now.UnixMilli(), CreatedByIdentityName: identity,
	})
	require.NoError(r.t, err)
	r.checker.events.Publish(r.site, events.ModelChange(r.site, events.Created, row))
}

// Two sensors that read 9 mg/dL apart, 30 seconds after each other, are one glucose: the alarms of a change are asked
// of the one source that is kept, so the difference between the sensors is not a rise or a drop
func TestTwoSourcesCloseTogetherAreNoFastRiseOrDrop(t *testing.T) {
	r := newRig(t)
	identity := r.identities()[0]
	require.NoError(t, r.control.UpdateSiteIdentitySettings(t.Context(), controldb.UpdateSiteIdentitySettingsParams{ID: identity.ID, SiteID: r.site, SettingsJson: settings.StoredOf(settings.Settings{
		Alarms: settings.Alarms{FastRise: settings.ChangeAlarm{Enabled: new(true), Mgdl: new(int64(5))}, FastDrop: settings.ChangeAlarm{Enabled: new(true), Mgdl: new(int64(5))},
			LowPrediction: settings.TimedAlarm{Enabled: new(true)}}})}))
	for range 6 {
		r.readingFrom("dexcom_connector", 100)
		require.Empty(t, r.check(false))
		r.now = r.now.Add(30 * time.Second)
		r.readingFrom("libre_connector", 91)
		require.Empty(t, r.check(false))
		r.now = r.now.Add(30 * time.Second)
		r.readingFrom("libre_connector", 109)
		require.Empty(t, r.check(false))
		r.now = r.now.Add(4 * time.Minute)
	}
	// The same source that reads again in the minute is a change: its newest reading is the glucose
	r.readingFrom("dexcom_connector", 100)
	require.Empty(t, r.check(false))
	r.now = r.now.Add(30 * time.Second)
	r.readingFrom("dexcom_connector", 106)
	require.Equal(t, []alarms.Type{alarms.FastRise}, r.check(false)[identity.ID].Alerting)
}
