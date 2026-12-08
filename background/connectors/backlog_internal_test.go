package connectors

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/background/check_alarms"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/events"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/models/libremodels"
	"nighttroop.t1d.nz/server/nightscoutapi/nsutils"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/settings"
	"nighttroop.t1d.nz/utils/testutils"
)

// A sync that brings many readings is one change: each is published once all of them are stored, so the check of
// the alarms that the first wakes reads them all. Here each reading published is checked before the next is
// published: a sync of 30 minutes with an urgent low 20 minutes ago, and in range now, starts no alarm, from a
// Nightscout (each document its own write) or from Libre and Dexcom (one write).
func TestASyncOfManyReadingsIsCheckedAsOneChange(t *testing.T) {
	// backlog is each reading, the oldest first, as its mg/dL and how many minutes old it is
	backlog := [][2]float64{{100, 30}, {60, 25}, {45, 20}, {50, 15}, {70, 10}, {95, 5}, {110, 0}}
	at := func(minutesAgo float64) time.Time {
		return time.Now().Add(-time.Duration(minutesAgo * float64(time.Minute)))
	}
	tests := []struct {
		name string
		sync func(t *testing.T, jobs *ConnectorJobManager, jobInfo *ConnectorJobInfo) int
	}{
		{"Nightscout", func(t *testing.T, jobs *ConnectorJobManager, jobInfo *ConnectorJobInfo) int {
			docs := []map[string]any{}
			for _, reading := range backlog {
				docs = append(docs, map[string]any{"type": "sgv", "sgv": reading[0], "date": float64(at(reading[1]).UnixMilli())})
			}
			added, err := jobs.createNightscoutDocuments(t.Context(), jobInfo, nsutils.Entries, docs, createDocuments)
			require.NoError(t, err)
			return added
		}},
		{"Libre", func(t *testing.T, _ *ConnectorJobManager, jobInfo *ConnectorJobInfo) int {
			readings := []libremodels.Reading{}
			for _, reading := range backlog {
				readings = append(readings, libremodels.Reading{Mgdl: reading[0], FactoryTime: at(reading[1])})
			}
			added, err := keepReadings(t.Context(), jobInfo.Site, readings, func(r libremodels.Reading) sitedb.CreateGlucoseReadingParams {
				return libremodels.ReadingToCreate(r, "libre_connector")
			}, func(err error, _ libremodels.Reading) { require.NoError(t, err) })
			require.NoError(t, err)
			return added
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cfg, controlDB, created := testutils.NewControlDBWithSite(t)
			siteID := created.SiteDB.Subdomain
			require.NoError(t, controlDB.Queries.UpdateSiteSettings(t.Context(), controldb.UpdateSiteSettingsParams{ID: siteID,
				SettingsJson: settings.StoredOf(settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)}}})}))
			siteDB, siteModel, err := controlDB.GetSite(t.Context(), siteID)
			require.NoError(t, err)
			jobInfo := &ConnectorJobInfo{SiteID: siteID, Type: consts.ConnectorTypeNightscout, ctx: t.Context(),
				Site: &ConnectorSite{SiteModel: siteModel, SiteDB: siteDB, ControlDB: controlDB, Config: cfg}}
			checker := check_alarms.NewChecker(cfg, controlDB)
			// seen is how many readings the site had as each reading was published
			var seen []int
			defer cfg.Events.Subscribe(siteID, func(event events.Event) {
				if _, is := event.Model.(*sitedb.GlucoseReading); is {
					rows, err := siteDB.Queries().SearchGlucoseReadings(context.Background(), sitedb.SearchGlucoseReadingsParams{Limit: 100})
					require.NoError(t, err)
					seen = append(seen, len(rows))
					require.NoError(t, checker.Check(context.Background(), true))
				}
			})()

			require.Equal(t, len(backlog), test.sync(t, SetupConnectorJobManager(cfg, controlDB), jobInfo))
			require.Equal(t, []int{7, 7, 7, 7, 7, 7, 7}, seen)
			require.True(t, checker.Stop(10*time.Second))
			transitions, err := db.AlarmTransitions(t.Context(), controlDB.Alarms.Queries, siteID, 0, math.MaxInt64, nil, 100)
			require.NoError(t, err)
			require.Empty(t, transitions)
		})
	}
}
