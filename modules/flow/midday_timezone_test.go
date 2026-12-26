package flow

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// MIDDAY_TIMEZONE's time zone is always at least 5 hours from its midnight, whatever the hour UTC, in New Zealand's
// summer and winter, so a test of today's data never runs across it
func TestMiddayTimezone(t *testing.T) {
	auckland, err := time.LoadLocation("Pacific/Auckland")
	require.NoError(t, err)
	for _, day := range []time.Time{time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC), time.Date(2026, 7, 15, 0, 0, 0, 0, time.UTC)} {
		for minute := 0; minute < 24*60; minute += 15 {
			now := day.Add(time.Duration(minute) * time.Minute)
			location := time.UTC
			if middayTimezone(now) == "Pacific/Auckland" {
				location = auckland
			}
			local := now.In(location)
			sinceMidnight := local.Sub(time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, location))
			require.True(t, sinceMidnight >= 5*time.Hour && sinceMidnight <= 19*time.Hour, "%s is %s in %s", now, local.Format("15:04"), location)
		}
	}
}

// date, daytime and dayms are of the site's days: UTC, or MIDDAY_TIMEZONE's
func TestTemplateDayTimeInTheSitesTimezone(t *testing.T) {
	utc, err := templateDayTime(map[string]any{}, 0, 0)
	require.NoError(t, err)
	require.Equal(t, time.UTC, utc.Location())
	zoned, err := templateDayTime(map[string]any{"site_timezone": "Pacific/Auckland"}, -1, 720)
	require.NoError(t, err)
	require.Equal(t, "Pacific/Auckland", zoned.Location().String())
	require.Equal(t, 12, zoned.Hour())
	require.Equal(t, time.Now().In(zoned.Location()).AddDate(0, 0, -1).Format(time.DateOnly), zoned.Format(time.DateOnly))
}

// now and started take minutes to add, so a step can check a time of day that is not now, as the end of a snooze
func TestTemplateNowAndStartedAddMinutes(t *testing.T) {
	ctx := map[string]any{"started": time.Date(2026, 3, 1, 23, 45, 0, 0, time.UTC)}
	got, err := Render(`{{ started "Pacific/Auckland" "2006-01-02 15:04" }} {{ started "Pacific/Auckland" "2006-01-02 3:04 PM" 30 }} {{ started "UTC" "15:04" -60 }}`, ctx)
	require.NoError(t, err)
	require.Equal(t, "2026-03-02 12:45 2026-03-02 1:15 PM 22:45", got)

	before := time.Now().UTC().AddDate(0, 0, 2).Format(time.DateOnly)
	got, err = Render(`{{ now "UTC" "2006-01-02" 2880 }}`, map[string]any{})
	require.NoError(t, err)
	require.Contains(t, []string{before, time.Now().UTC().AddDate(0, 0, 2).Format(time.DateOnly)}, got, "2 days on, though midnight passes in the test")
	_, err = Render(`{{ now "Nowhere/Zone" "15:04" 30 }}`, map[string]any{})
	require.Error(t, err)
}
