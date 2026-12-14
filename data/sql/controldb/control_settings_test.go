package controldb_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/retention"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/testutils"
)

// A site's control settings are read from its column: none set is the server's defaults, one set is the site's own,
// and a change of the server's default moves only the sites with none set
func TestControlSettingsInEffect(t *testing.T) {
	cfg := &config.ServerConfig{RetentionHotDays: 31}
	byDefault, own := &controldb.Site{ControlSettingsJson: `{}`}, &controldb.Site{ControlSettingsJson: `{"max_db_size_kb":40960,"retention_hot_days":7}`}
	now := time.Date(2026, 6, 15, 13, 0, 0, 0, time.UTC)
	day := func(month time.Month, day int) time.Time { return time.Date(2026, month, day, 0, 0, 0, 0, time.UTC) }

	require.Equal(t, int64(20480), byDefault.MaxDBSizeKB())
	require.Equal(t, controldb.DefaultMaxDBSizeKB, byDefault.MaxDBSizeKB())
	require.Equal(t, 31, byDefault.ControlSettings().HotDays(cfg))
	require.Equal(t, day(5, 15), byDefault.HotSince(now, cfg))
	require.Equal(t, int64(40960), own.MaxDBSizeKB())
	require.Equal(t, 7, own.ControlSettings().HotDays(cfg))
	require.Equal(t, day(6, 8), own.HotSince(now, cfg))

	// RETENTION_HOT_DAYS becomes 10: the site with none set follows it, the site with its own does not
	cfg.RetentionHotDays = 10
	require.Equal(t, 10, byDefault.ControlSettings().HotDays(cfg))
	require.Equal(t, day(6, 5), byDefault.HotSince(now, cfg))
	require.Equal(t, 7, own.ControlSettings().HotDays(cfg))
	require.Equal(t, day(6, 8), own.HotSince(now, cfg))

	// A row that cannot be read, a site with no row, and no config have the defaults
	for _, site := range []*controldb.Site{{ControlSettingsJson: `{"retention_hot_days":"many"}`}, {}, nil} {
		require.Equal(t, controldb.DefaultMaxDBSizeKB, site.MaxDBSizeKB())
		require.Equal(t, retention.DefaultHotDays, site.ControlSettings().HotDays(nil))
	}
}

// A control setting is refused outside its bounds, and not set is never refused
func TestControlSettingsBounds(t *testing.T) {
	for _, test := range []struct {
		name   string
		sizeKB *int64
		days   *int
		want   error
	}{
		{"none set", nil, nil, nil},
		{"the least", new(int64(1024)), new(3), nil},
		{"the most", new(int64(1 << 20)), new(3650), nil},
		{"a limit under 1 MB", new(int64(1023)), nil, controldb.ErrMaxDBSizeKB},
		{"a limit of nothing", new(int64(0)), nil, controldb.ErrMaxDBSizeKB},
		{"a limit below nothing", new(int64(-20480)), nil, controldb.ErrMaxDBSizeKB},
		{"a limit over 1 GB", new(int64(1<<20 + 1)), nil, controldb.ErrMaxDBSizeKB},
		{"fewer hot days than the least", nil, new(retention.MinHotDays - 1), controldb.ErrRetentionHotDays},
		{"no hot days", nil, new(0), controldb.ErrRetentionHotDays},
		{"more than 10 years of hot days", nil, new(3651), controldb.ErrRetentionHotDays},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.Equal(t, test.want, controldb.ControlSettings{MaxDbSizeKb: test.sizeKB, RetentionHotDays: test.days}.Validate())
		})
	}
}

// Only what is set is stored. A key of a later release is read without error, is not in effect, and is stored again
// as it was when the settings change, so a release that does not know it does not lose it.
func TestControlSettingsKeepTheKeysOfALaterRelease(t *testing.T) {
	require.Equal(t, `{}`, controldb.ControlSettings{}.Stored())
	require.Equal(t, `{"max_db_size_kb":2048}`, controldb.ControlSettings{MaxDbSizeKb: new(int64(2048))}.Stored())

	stored := `{"max_devices":{"phones":4},"max_identities":12,"retention_hot_days":7}`
	was, err := controldb.ParseControlSettings(stored)
	require.NoError(t, err)
	require.Equal(t, 7, *was.RetentionHotDays)
	require.Nil(t, was.MaxDbSizeKb)
	require.Equal(t, stored, was.Stored())
	require.Equal(t, 7, (&controldb.Site{ControlSettingsJson: stored}).ControlSettings().HotDays(nil))

	// An admin sets a DB size limit and clears the hot days: the later keys stay
	cfg := &config.ServerConfig{RetentionHotDays: 7}
	set := controldb.ControlSettings{MaxDbSizeKb: new(int64(4096))}.ReplacingAt(was, time.Now(), cfg)
	require.Equal(t, `{"max_db_size_kb":4096,"max_devices":{"phones":4},"max_identities":12}`, set.Stored())

	_, err = controldb.ParseControlSettings(`[]`)
	require.Error(t, err)
	_, err = controldb.ParseControlSettings(`{"max_db_size_kb":"big"}`)
	require.Error(t, err)
}

// Rows older than a site's hot days are deleted. With more hot days set, the days whose rows may be gone stay cold:
// the start of the hot days does not go back past where it was, and a day more. It moves on from there as time passes.
// With fewer hot days set, the start moves forward at once.
func TestControlSettingsHotDaysNeverGoBack(t *testing.T) {
	cfg := &config.ServerConfig{RetentionHotDays: 31}
	now := time.Date(2026, 6, 15, 13, 0, 0, 0, time.UTC)
	day := func(month time.Month, day int) time.Time { return time.Date(2026, month, day, 0, 0, 0, 0, time.UTC) }
	days := func(days int) controldb.ControlSettings { return controldb.ControlSettings{RetentionHotDays: &days} }

	// 31 (the default) to 7: the hot days start 7 days ago, at once
	lowered := days(7).ReplacingAt(controldb.ControlSettings{}, now, cfg)
	require.Nil(t, lowered.RetentionColdBefore)
	require.Equal(t, day(6, 8), lowered.HotSince(now, cfg))

	// 7 to 31: the rows from before 8 June may be deleted, so the days before 9 June stay cold days
	raised := days(31).ReplacingAt(lowered, now, cfg)
	require.Equal(t, day(6, 9), raised.HotSince(now, cfg))
	require.Equal(t, fmt.Sprintf(`{"retention_cold_before":%d,"retention_hot_days":31}`, day(6, 9).UnixMilli()), raised.Stored())
	// and to the default again, which is as many: nothing moves
	cleared := controldb.ControlSettings{}.ReplacingAt(raised, now, cfg)
	require.Equal(t, day(6, 9), cleared.HotSince(now, cfg))
	// A fortnight on, the hot days still start there, and 40 days on they start 31 days back
	require.Equal(t, day(6, 9), raised.HotSince(now.AddDate(0, 0, 14), cfg))
	require.Equal(t, day(6, 24), raised.HotSince(now.AddDate(0, 0, 40), cfg))
	// A save then drops the time, which is no longer needed, and one before then keeps it
	require.NotNil(t, days(31).ReplacingAt(raised, now.AddDate(0, 0, 14), cfg).RetentionColdBefore)
	require.Nil(t, days(31).ReplacingAt(raised, now.AddDate(0, 0, 40), cfg).RetentionColdBefore)

	// Raised again before then, to 60: still never before 9 June. Lowered to 3: 3 days ago, the time dropped.
	require.Equal(t, day(6, 9), days(60).ReplacingAt(raised, now, cfg).HotSince(now, cfg))
	again := days(3).ReplacingAt(raised, now, cfg)
	require.Nil(t, again.RetentionColdBefore)
	require.Equal(t, day(6, 12), again.HotSince(now, cfg))
	// No one sets the time: what a request sends for it is not kept
	sent := controldb.ControlSettings{RetentionColdBefore: new(int64(1))}.ReplacingAt(controldb.ControlSettings{}, now, cfg)
	require.Nil(t, sent.RetentionColdBefore)
}

// A site's control settings are stored up to their column's limit, and one byte more is refused
func TestControlSettingsAreStoredUpToTheirLimit(t *testing.T) {
	_, control, site := testutils.NewControlDBWithSite(t)
	q, ctx, siteID := control.Queries, t.Context(), site.SiteDB.Subdomain
	limit, ok := controldb.ColumnLimitOf("sites", "ControlSettingsJson")
	require.True(t, ok)
	of := func(bytes int) string {
		stored := `{"retention_hot_days":7,"later":""}`
		return strings.Replace(stored, `""`, `"`+strings.Repeat("x", bytes-len(stored))+`"`, 1)
	}
	rows, err := q.UpdateSiteControlSettings(ctx, controldb.UpdateSiteControlSettingsParams{ID: siteID, ControlSettingsJson: of(limit.MaxLength)})
	require.NoError(t, err)
	require.Equal(t, int64(1), rows)
	_, err = q.UpdateSiteControlSettings(ctx, controldb.UpdateSiteControlSettingsParams{ID: siteID, ControlSettingsJson: of(limit.MaxLength + 1)})
	require.Error(t, err)
	_, err = q.UpdateSiteControlSettings(ctx, controldb.UpdateSiteControlSettingsParams{ID: siteID, ControlSettingsJson: `{"retention_hot_days":`})
	require.Error(t, err, "what is not JSON is refused")
	row, err := q.GetSite(ctx, controldb.GetSiteParams{ID: siteID})
	require.NoError(t, err)
	require.Len(t, row.ControlSettingsJson, limit.MaxLength)
	require.Equal(t, 7, row.ControlSettings().HotDays(nil))
}
