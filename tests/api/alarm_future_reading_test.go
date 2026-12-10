package api_test

import (
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/background/check_alarms"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/settings"
)

// A reading dated well ahead of now, as from a phone with a wrong clock, would be the site's current reading until
// its time, and hide a real low from the alarms for as long. So no upload keeps one, on the site's API or
// Nightscout's, and one that is stored all the same hides nothing: the urgent low starts at the first real low.
func TestAReadingDatedWellAheadDoesNotStopAnAlarm(t *testing.T) {
	for _, ahead := range []time.Duration{2 * time.Hour, 48 * time.Hour} {
		t.Run(ahead.String(), func(t *testing.T) {
			s := newEventsSite(t)
			ctx, id := t.Context(), s.site.SiteDB.Subdomain
			site := &backlogSite{t: t, s: s, id: id, token: s.site.PwdNSToken, db: s.site.SiteDB.Queries()}
			pwd, err := s.controlDB.Queries.GetSiteIdentity(ctx, controldb.GetSiteIdentityParams{SiteID: id, Name: consts.FIRST_PWD_NAME})
			require.NoError(t, err)
			require.NoError(t, s.controlDB.Queries.UpdateSiteIdentitySettings(ctx, controldb.UpdateSiteIdentitySettingsParams{ID: pwd.ID, SiteID: id,
				SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)}}})}))
			checker := check_alarms.NewChecker(s.config, s.controlDB)
			at := time.Now().Add(ahead).UnixMilli()
			future := func(sgv float64) map[string]any {
				return map[string]any{"type": "sgv", "sgv": sgv, "date": at, "app": "ahead"}
			}

			// The site's Add Reading refuses it, saying why
			resp := s.request(consts.FIRST_ADMIN_NAME, consts.IdentityRoleAdmin, http.MethodPost, "/data/glucose",
				fmt.Sprintf(`{"reading": 6.5, "reading_type": "sgv", "occurred_at": %d}`, at))
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, http.StatusBadRequest, resp.StatusCode, string(body))
			require.Contains(t, string(body), "at most 15 minutes ahead of now")
			// Nightscout's API v3 refuses it, and a v1 batch and a socket's dbAdd leave it out and keep the rest
			require.Equal(t, http.StatusBadRequest, site.send("/api/v3/entries", true, future(121)))
			require.Equal(t, http.StatusOK, site.send("/api/v1/entries?token="+site.token, false, []map[string]any{future(122), reading{100, 10}.doc()}))
			site.socketBatch([]reading{{123, -ahead.Minutes()}, {101, 9}})
			rows, err := site.db.SearchGlucoseReadings(ctx, sitedb.SearchGlucoseReadingsParams{Limit: 10})
			require.NoError(t, err)
			require.Len(t, rows, 2)
			require.Equal(t, []float64{101, 100}, []float64{rows[0].Mgdl, rows[1].Mgdl})

			// One stored all the same, as by a server before it was refused
			_, err = site.db.CreateGlucoseReading(ctx, sitedb.CreateGlucoseReadingParams{ID: "ahead", Mgdl: 120, ReadingType: "sgv", OccurredAt: at, CreatedByIdentityName: "earlier"})
			require.NoError(t, err)
			require.NoError(t, checker.Check(ctx, true))
			require.Empty(t, site.transitions())

			// A real low a minute ago starts the urgent low at its check
			site.v1Batch([]reading{{50, 1}})
			require.NoError(t, checker.Check(ctx, false))
			require.True(t, checker.Stop(10*time.Second))
			require.Equal(t, []string{"urgent_low alerting rule"}, site.transitions())
		})
	}
}
