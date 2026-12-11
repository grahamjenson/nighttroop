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

// A reading within a minute and 10 mg/dL of the one before it, which a summary keeps as the same glucose, starts
// its alarm at once: the alarm does not wait for the reading after
func TestAReadingCloseToTheOneBeforeItStartsItsAlarmAtOnce(t *testing.T) {
	type step struct {
		after time.Duration
		mgdl  float64
	}
	tests := []struct {
		name     string
		readings []step
		alarm    alarms.Type
	}{
		{"72 then 68 in 30 seconds, urgent low 70", []step{{0, 100}, {5 * time.Minute, 72}, {30 * time.Second, 68}}, alarms.UrgentLow},
		{"248 then 252 in 30 seconds, urgent high 250", []step{{0, 200}, {5 * time.Minute, 248}, {30 * time.Second, 252}}, alarms.UrgentHigh},
		{"a reading each minute that falls 2 mg/dL", []step{{0, 75}, {time.Minute, 73}, {time.Minute, 71}, {time.Minute, 69}}, alarms.UrgentLow},
		{"a reading each minute that rises 2 mg/dL", []step{{0, 245}, {time.Minute, 247}, {time.Minute, 249}, {time.Minute, 251}}, alarms.UrgentHigh},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			r := newRig(t)
			identity := r.identities()[0]
			require.NoError(t, r.control.UpdateSiteIdentitySettings(t.Context(), controldb.UpdateSiteIdentitySettingsParams{ID: identity.ID, SiteID: r.site, SettingsJson: settings.StoredOf(settings.Settings{
				Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)}, UrgentHigh: settings.Alarm{Enabled: new(true)}},
				Range:  settings.GlucoseRange{UrgentLowMgdl: new(int64(70)), UrgentHighMgdl: new(int64(250))}})}))
			for i, reading := range test.readings {
				r.now = r.now.Add(reading.after)
				r.reading(reading.mgdl)
				sent := r.check(false)
				if i < len(test.readings)-1 {
					require.Empty(t, sent, "the reading of %v is not over the threshold", reading.mgdl)
					continue
				}
				require.Equal(t, alarms.Checked{IdentityID: identity.ID, Notifications: notified(alarms.Started, test.alarm, r.now),
					Alerting: []alarms.Type{test.alarm}}, sent[identity.ID], "the alarm starts at the reading of %v", reading.mgdl)
			}
		})
	}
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
