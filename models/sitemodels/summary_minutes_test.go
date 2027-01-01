package sitemodels

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/utils/consts"
)

func TestSummaryMinutes(t *testing.T) {
	since := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	until := since + 4*time.Hour.Milliseconds()
	minute := func(m int64) int64 { return since + m*60_000 }
	str := func(s string) *string { return &s }
	targets := func(mgdl string) *string { return str(`[{"time":"00:00","value":` + mgdl + `,"timeAsSeconds":0}]`) }
	// 0.5 U/hr from midnight and 0.8 U/hr from 2am
	basalRates := str(`[{"time":"00:00","value":0.5,"timeAsSeconds":0},{"time":"02:00","value":0.8,"timeAsSeconds":7200}]`)
	defaultProfile := &sitedb.ProfilePreset{OccurredAt: since - 1000, TargetsLowJson: targets("100"), TargetsHighJson: targets("160"), BasalRatesJson: basalRates}
	mgdl, mmol := consts.UnitsMGDL, consts.UnitsMMOLL
	// Base is 1.0 U/hr all day and High 2.0 U/hr, as AAPS switches between profiles
	base := &sitedb.ProfilePreset{OccurredAt: since - 1000, BasalRatesJson: str(`[{"time":"00:00","value":1.0,"timeAsSeconds":0}]`)}
	high := str(`[{"time":"00:00","value":2.0,"timeAsSeconds":0}]`)
	// A temporary switch to High from 01:00 for 10 minutes
	toHigh := []*sitedb.ProfileSwitch{{OccurredAt: minute(60), DurationMinutes: 10, BasalRatesJson: high}}
	// 1.0 U/hr until 06:00 and 1.2 U/hr from then, in a timezone 4 hours ahead of UTC, so 06:00 there is 02:00 UTC
	sixAM := &sitedb.ProfilePreset{OccurredAt: since - 1000, Timezone: str("Etc/GMT-4"), BasalRatesJson: str(`[{"time":"00:00","value":1.0,"timeAsSeconds":0},{"time":"06:00","value":1.2,"timeAsSeconds":21600}]`)}

	type want struct {
		minute           int64
		low, high, basal *float64
	}
	tests := []struct {
		name     string
		units    *consts.Units
		defaults []*sitedb.ProfilePreset
		switches []*sitedb.ProfileSwitch
		targets  []*SiteTempTarget
		basals   []*SiteTempBasal
		want     []want
	}{
		{
			name:  "with nothing in force every minute is null",
			units: &mgdl,
			want:  []want{{0, nil, nil, nil}, {240, nil, nil, nil}},
		},
		{
			name:     "the default profile's schedules, through the day",
			units:    &mgdl,
			defaults: []*sitedb.ProfilePreset{defaultProfile},
			want:     []want{{0, new(100.0), new(160.0), new(0.5)}, {119, new(100.0), new(160.0), new(0.5)}, {120, new(100.0), new(160.0), new(0.8)}},
		},
		{
			name:     "a default uploaded during the summary applies from then",
			units:    &mgdl,
			defaults: []*sitedb.ProfilePreset{defaultProfile, {OccurredAt: minute(60), TargetsLowJson: targets("90"), TargetsHighJson: targets("150"), BasalRatesJson: basalRates}},
			want:     []want{{59, new(100.0), new(160.0), new(0.5)}, {60, new(90.0), new(150.0), new(0.5)}},
		},
		{
			name:     "targets are in the settings' units",
			units:    &mmol,
			defaults: []*sitedb.ProfilePreset{defaultProfile},
			want:     []want{{0, new(mmol.FromMGDL(100)), new(mmol.FromMGDL(160)), new(0.5)}},
		},
		{
			name:     "a switch's schedules, percent and timeshift override the default",
			units:    &mgdl,
			defaults: []*sitedb.ProfilePreset{defaultProfile},
			// Shifted two hours forward, at 00:30 it is 02:30 in the profile, so 0.8 U/hr, at 50%
			switches: []*sitedb.ProfileSwitch{{OccurredAt: minute(30), TargetsLowJson: targets("110"), TargetsHighJson: targets("140"), BasalRatesJson: basalRates, Multiplier: new(0.5), Timeshift: new(int64(120))}},
			want:     []want{{29, new(100.0), new(160.0), new(0.5)}, {30, new(110.0), new(140.0), new(0.4)}},
		},
		{
			name:     "a switch without schedules keeps the default's, at its percent",
			units:    &mgdl,
			defaults: []*sitedb.ProfilePreset{defaultProfile},
			switches: []*sitedb.ProfileSwitch{{OccurredAt: minute(30), Multiplier: new(2.0)}},
			want:     []want{{30, new(100.0), new(160.0), new(1.0)}},
		},
		{
			name:     "a switch with a duration hands back to the last switch without one",
			units:    &mgdl,
			defaults: []*sitedb.ProfilePreset{defaultProfile},
			switches: []*sitedb.ProfileSwitch{
				{OccurredAt: minute(10), TargetsLowJson: targets("110")},
				{OccurredAt: minute(30), DurationMinutes: 30, TargetsLowJson: targets("120")},
			},
			want: []want{{10, new(110.0), new(160.0), new(0.5)}, {30, new(120.0), new(160.0), new(0.5)}, {59, new(120.0), new(160.0), new(0.5)}, {60, new(110.0), new(160.0), new(0.5)}},
		},
		{
			name:     "a profile's own timezone reads its schedule",
			units:    &mgdl,
			// 00:00 UTC is 13:00 in Auckland in January, after the 2am change
			defaults: []*sitedb.ProfilePreset{{OccurredAt: since - 1000, Timezone: str("Pacific/Auckland"), BasalRatesJson: basalRates}},
			want:     []want{{0, nil, nil, new(0.8)}},
		},
		{
			name:     "a temp target overrides the targets until it ends, even one started before the summary",
			units:    &mgdl,
			defaults: []*sitedb.ProfilePreset{defaultProfile},
			targets:  []*SiteTempTarget{{OccurredAt: minute(-10), DurationMinutes: 20, LowTarget: 140, HighTarget: 150}, {OccurredAt: minute(60), DurationMinutes: 30, LowTarget: 80, HighTarget: 90}},
			want:     []want{{9, new(140.0), new(150.0), new(0.5)}, {10, new(100.0), new(160.0), new(0.5)}, {60, new(80.0), new(90.0), new(0.5)}, {90, new(100.0), new(160.0), new(0.5)}},
		},
		{
			name:     "a newer temp target replaces an older one, as one of no duration cancels it",
			units:    &mgdl,
			defaults: []*sitedb.ProfilePreset{defaultProfile},
			targets:  []*SiteTempTarget{{OccurredAt: minute(0), DurationMinutes: 120, LowTarget: 140, HighTarget: 150}, {OccurredAt: minute(30), DurationMinutes: 0}},
			want:     []want{{29, new(140.0), new(150.0), new(0.5)}, {30, new(100.0), new(160.0), new(0.5)}},
		},
		{
			name:     "a temp basal's rate overrides the basal",
			units:    &mgdl,
			defaults: []*sitedb.ProfilePreset{defaultProfile},
			basals:   []*SiteTempBasal{{OccurredAt: minute(10), DurationMinutes: 20, Rate: new(0.0)}, {OccurredAt: minute(60), DurationMinutes: 30, Rate: new(0.25)}},
			want:     []want{{10, new(100.0), new(160.0), new(0.0)}, {30, new(100.0), new(160.0), new(0.5)}, {60, new(100.0), new(160.0), new(0.25)}},
		},
		{
			// Its rate is the U/hr given while it runs, even after the schedule changes at 2am
			name:     "a temp basal's rate is kept through a change of schedule",
			units:    &mgdl,
			defaults: []*sitedb.ProfilePreset{defaultProfile},
			basals:   []*SiteTempBasal{{OccurredAt: minute(90), DurationMinutes: 60, Rate: new(0.25)}},
			want:     []want{{119, new(100.0), new(160.0), new(0.25)}, {120, new(100.0), new(160.0), new(0.25)}, {150, new(100.0), new(160.0), new(0.8)}},
		},
		{
			// AAPS's 150% from 01:05 for 30 minutes, 3.0 U/hr at its start on High, is 1.5 U/hr once the switch ends
			name:     "a temp basal's multiplier is of the basal each minute, after a switch ends",
			units:    &mgdl,
			defaults: []*sitedb.ProfilePreset{base},
			switches: toHigh,
			basals:   []*SiteTempBasal{{OccurredAt: minute(65), DurationMinutes: 30, Multiplier: new(1.5)}},
			want:     []want{{64, nil, nil, new(2.0)}, {65, nil, nil, new(3.0)}, {69, nil, nil, new(3.0)}, {70, nil, nil, new(1.5)}, {94, nil, nil, new(1.5)}, {95, nil, nil, new(1.0)}},
		},
		{
			// 50% from 05:45 to 06:45 is 0.5 U/hr until 06:00 and 0.6 U/hr from then
			name:     "a temp basal's multiplier changes with the schedule",
			units:    &mgdl,
			defaults: []*sitedb.ProfilePreset{sixAM},
			basals:   []*SiteTempBasal{{OccurredAt: minute(105), DurationMinutes: 60, Multiplier: new(0.5)}},
			want:     []want{{104, nil, nil, new(1.0)}, {105, nil, nil, new(0.5)}, {119, nil, nil, new(0.5)}, {120, nil, nil, new(0.6)}, {164, nil, nil, new(0.6)}, {165, nil, nil, new(1.2)}},
		},
		{
			name:     "an absolute temp basal keeps its rate after a switch ends",
			units:    &mgdl,
			defaults: []*sitedb.ProfilePreset{base},
			switches: toHigh,
			basals:   []*SiteTempBasal{{OccurredAt: minute(65), DurationMinutes: 30, Rate: new(3.0)}},
			want:     []want{{65, nil, nil, new(3.0)}, {70, nil, nil, new(3.0)}, {94, nil, nil, new(3.0)}, {95, nil, nil, new(1.0)}},
		},
		{
			// Without a scheduled basal to take it of, it gives no basal the summary knows, as with no profile at all
			name:   "a temp basal's multiplier is no basal without a profile",
			units:  &mgdl,
			basals: []*SiteTempBasal{{OccurredAt: minute(0), DurationMinutes: 10, Multiplier: new(1.5)}},
			want:   []want{{0, nil, nil, nil}, {9, nil, nil, nil}, {10, nil, nil, nil}},
		},
		{
			name:   "a temp basal's rate is in force without a profile",
			units:  &mgdl,
			basals: []*SiteTempBasal{{OccurredAt: minute(0), DurationMinutes: 10, Rate: new(1.2)}},
			want:   []want{{0, nil, nil, new(1.2)}, {10, nil, nil, nil}},
		},
		{
			// A suspended pump, as AAPS sends one, or Loop with no duration until the pump resumes
			name:     "a suspend of no duration is a basal of 0 until the next temp basal",
			units:    &mgdl,
			defaults: []*sitedb.ProfilePreset{defaultProfile},
			basals:   []*SiteTempBasal{{OccurredAt: minute(10), Rate: new(0.0), Type: str(PumpSuspendType)}, {OccurredAt: minute(60), DurationMinutes: 30, Rate: new(0.25)}},
			want:     []want{{9, new(100.0), new(160.0), new(0.5)}, {10, new(100.0), new(160.0), new(0.0)}, {59, new(100.0), new(160.0), new(0.0)}, {60, new(100.0), new(160.0), new(0.25)}, {90, new(100.0), new(160.0), new(0.5)}},
		},
		{
			name:     "a suspend that is the newest temp basal is a basal of 0 to the end",
			units:    &mgdl,
			defaults: []*sitedb.ProfilePreset{defaultProfile},
			basals:   []*SiteTempBasal{{OccurredAt: minute(200), Rate: new(0.0), Type: str(PumpSuspendType)}},
			want:     []want{{199, new(100.0), new(160.0), new(0.8)}, {200, new(100.0), new(160.0), new(0.0)}, {240, new(100.0), new(160.0), new(0.0)}},
		},
		{
			// Loop and Trio send a Resume Pump event, see EndSuspends
			name:     "a suspend of no duration that resumed is a basal of 0 until it resumed",
			units:    &mgdl,
			defaults: []*sitedb.ProfilePreset{defaultProfile},
			basals:   []*SiteTempBasal{{OccurredAt: minute(10), Rate: new(0.0), Type: str(PumpSuspendType), ResumedAt: new(minute(25))}},
			want:     []want{{10, new(100.0), new(160.0), new(0.0)}, {24, new(100.0), new(160.0), new(0.0)}, {25, new(100.0), new(160.0), new(0.5)}},
		},
		{
			// Loop sends the suspend again with its duration once the pump resumes, as AAPS ends one
			name:     "a suspend with a duration ends after it",
			units:    &mgdl,
			defaults: []*sitedb.ProfilePreset{defaultProfile},
			basals:   []*SiteTempBasal{{OccurredAt: minute(10), DurationMinutes: 20, Rate: new(0.0), Type: str(PumpSuspendType)}},
			want:     []want{{10, new(100.0), new(160.0), new(0.0)}, {29, new(100.0), new(160.0), new(0.0)}, {30, new(100.0), new(160.0), new(0.5)}},
		},
		{
			// The careportal sends a cancel as a temp basal of 0 minutes with no rate, stored as a rate of 0, and Trio as
			// one of rate 0. The summary reads a suspended pump by its type, not its reason.
			name:     "a temp basal of no duration that is not a suspended pump cancels the running one",
			units:    &mgdl,
			defaults: []*sitedb.ProfilePreset{defaultProfile},
			basals: []*SiteTempBasal{{OccurredAt: minute(10), DurationMinutes: 60, Rate: new(1.5)}, {OccurredAt: minute(30), Rate: new(0.0)},
				{OccurredAt: minute(100), DurationMinutes: 60, Rate: new(1.5)}, {OccurredAt: minute(120), Rate: new(0.0), Reason: str("suspend")}},
			want: []want{{29, new(100.0), new(160.0), new(1.5)}, {30, new(100.0), new(160.0), new(0.5)}, {80, new(100.0), new(160.0), new(0.5)},
				{110, new(100.0), new(160.0), new(1.5)}, {130, new(100.0), new(160.0), new(0.8)}},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			minutes := NewProfiles(time.UTC, test.defaults, test.switches).Minutes(since, until, test.units, test.targets, test.basals)
			require.Len(t, minutes, 241)
			for _, w := range test.want {
				got := minutes[w.minute]
				require.Equal(t, w.low, got.LowTarget, "low target at minute %d", w.minute)
				require.Equal(t, w.high, got.HighTarget, "high target at minute %d", w.minute)
				if w.basal == nil {
					require.Nil(t, got.Basal, "basal at minute %d", w.minute)
				} else {
					require.InDelta(t, *w.basal, *got.Basal, 1e-9, "basal at minute %d", w.minute)
				}
			}
		})
	}
}

func TestProfilesBasalAt(t *testing.T) {
	day := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	at := func(hour, minute int) int64 {
		return day.Add(time.Duration(hour)*time.Hour + time.Duration(minute)*time.Minute).UnixMilli()
	}
	str := func(s string) *string { return &s }
	// 0.5 U/hr from midnight and 0.8 U/hr from 2am
	basalRates := str(`[{"time":"00:00","value":0.5,"timeAsSeconds":0},{"time":"02:00","value":0.8,"timeAsSeconds":7200}]`)
	utc := []*sitedb.ProfilePreset{{OccurredAt: day.UnixMilli() - 1000, BasalRatesJson: basalRates}}
	// Auckland is 13 hours ahead in January, so its 2am is 13:00 UTC
	auckland := []*sitedb.ProfilePreset{{OccurredAt: day.UnixMilli() - 1000, BasalRatesJson: basalRates, Timezone: str("Pacific/Auckland")}}
	newYork, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)

	tests := []struct {
		name     string
		ms       int64
		location *time.Location
		defaults []*sitedb.ProfilePreset
		switches []*sitedb.ProfileSwitch
		want     *float64
	}{
		{name: "without a profile there is no basal", ms: at(1, 0), location: time.UTC},
		{name: "a profile uploaded after the temp basal is not in force", ms: at(1, 0), location: time.UTC, defaults: []*sitedb.ProfilePreset{{OccurredAt: at(2, 0), BasalRatesJson: basalRates}}},
		{name: "before a schedule's boundary its rate", ms: at(1, 59), location: time.UTC, defaults: utc, want: new(0.5)},
		{name: "from a schedule's boundary its next rate", ms: at(2, 0), location: time.UTC, defaults: utc, want: new(0.8)},
		{name: "late in the day the last rate", ms: at(23, 59), location: time.UTC, defaults: utc, want: new(0.8)},
		{name: "in the profile's timezone, before its 2am", ms: at(12, 59), location: time.UTC, defaults: auckland, want: new(0.5)},
		{name: "in the profile's timezone, from its 2am", ms: at(13, 0), location: time.UTC, defaults: auckland, want: new(0.8)},
		{name: "a profile without a timezone is in the site's, before its 2am", ms: at(6, 59), location: newYork, defaults: utc, want: new(0.5)},
		{name: "a profile without a timezone is in the site's, from its 2am", ms: at(7, 0), location: newYork, defaults: utc, want: new(0.8)},
		{
			// Shifted two hours forward, at 00:30 it is 02:30 in the profile, so 0.8 U/hr, at 200% is 1.6
			name: "a profile switch's multiplier and timeshift", ms: at(0, 30), location: time.UTC, defaults: utc,
			switches: []*sitedb.ProfileSwitch{{OccurredAt: at(0, 10), BasalRatesJson: basalRates, Multiplier: new(2.0), Timeshift: new(int64(120))}},
			want:     new(1.6),
		},
		{
			name: "a profile switch that has ended hands back to the default", ms: at(1, 0), location: time.UTC, defaults: utc,
			switches: []*sitedb.ProfileSwitch{{OccurredAt: at(0, 10), DurationMinutes: 30, Multiplier: new(2.0)}},
			want:     new(0.5),
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := NewProfiles(test.location, test.defaults, test.switches).BasalAt(test.ms)
			if test.want == nil {
				require.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			require.InDelta(t, *test.want, *got, 1e-9)
		})
	}
}

// BenchmarkProfilesBasalAt is a temp basal's percent read through the most profile switches its week can have, each in its
// own timezone as Nightscout uploaders give them
func BenchmarkProfilesBasalAt(b *testing.B) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	timezone := "Pacific/Auckland"
	basalRates := `[{"time":"00:00","value":0.5,"timeAsSeconds":0},{"time":"02:00","value":0.8,"timeAsSeconds":7200}]`
	switches := make([]*sitedb.ProfileSwitch, 1000)
	for i := range switches {
		switches[i] = &sitedb.ProfileSwitch{OccurredAt: at - int64(len(switches)-i)*60_000, Timezone: &timezone, BasalRatesJson: &basalRates}
	}
	b.ReportAllocs()
	for b.Loop() {
		NewProfiles(time.UTC, nil, switches).BasalAt(at)
	}
}

// A temp basal kept as a rate gives it, and one kept as a multiplier that times the scheduled basal; each gives the
// other at its start from the scheduled basal then
func TestTempBasalRateAt(t *testing.T) {
	tests := []struct {
		name             string
		basal            SiteTempBasal
		scheduled        *float64
		rate, multiplier *float64
	}{
		{name: "a rate is its rate, over the scheduled basal", basal: SiteTempBasal{Rate: new(1.2)}, scheduled: new(0.8), rate: new(1.2), multiplier: new(1.5)},
		{name: "a rate without a scheduled basal has no multiplier", basal: SiteTempBasal{Rate: new(1.2)}, rate: new(1.2)},
		{name: "a rate over a basal of 0 has no multiplier", basal: SiteTempBasal{Rate: new(1.2)}, scheduled: new(0.0), rate: new(1.2)},
		{name: "a rate over 11 times the basal has no multiplier", basal: SiteTempBasal{Rate: new(1.2)}, scheduled: new(0.1), rate: new(1.2)},
		{name: "a rate of 0 is a multiplier of 0", basal: SiteTempBasal{Rate: new(0.0)}, scheduled: new(0.8), rate: new(0.0), multiplier: new(0.0)},
		{name: "a multiplier is of the scheduled basal", basal: SiteTempBasal{Multiplier: new(1.1)}, scheduled: new(0.75), rate: new(0.825), multiplier: new(1.1)},
		{name: "a zero temp is no basal", basal: SiteTempBasal{Multiplier: new(0.0)}, scheduled: new(0.75), rate: new(0.0), multiplier: new(0.0)},
		{name: "a multiplier without a scheduled basal has no rate", basal: SiteTempBasal{Multiplier: new(0.5)}, multiplier: new(0.5)},
		{name: "neither has neither", basal: SiteTempBasal{}, scheduled: new(0.75)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			require.Equal(t, test.rate, test.basal.RateAt(test.scheduled))
			require.Equal(t, test.multiplier, test.basal.MultiplierAt(test.scheduled))
			// At its start is at its scheduled basal
			test.basal.ScheduledBasal = test.scheduled
			require.Equal(t, test.rate, test.basal.StartRate())
			require.Equal(t, test.multiplier, test.basal.StartMultiplier())
		})
	}
}

// What the profiles had in force at a time: each of a profile's schedules, the sensitivity in its own units read as the
// settings', a switch's percent scaling the basal and dividing the sensitivity and carb ratio, and a switch without a
// schedule keeping the default's
func TestProfilesAt(t *testing.T) {
	day := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	at := func(hour int) int64 { return day.Add(time.Duration(hour) * time.Hour).UnixMilli() }
	schedule := func(first, from2 float64) *string {
		return new(fmt.Sprintf(`[{"time":"00:00","value":%v,"timeAsSeconds":0},{"time":"02:00","value":%v,"timeAsSeconds":7200}]`, first, from2))
	}
	mgdl, mmol := new(consts.UnitsMGDL), new(consts.UnitsMMOLL)
	profile := &sitedb.ProfilePreset{OccurredAt: at(0) - 1000, BasalRatesJson: schedule(0.5, 0.8), InsulinSensitivitiesJson: schedule(2.5, 3),
		CarbRatiosJson: schedule(10, 12), TargetsLowJson: schedule(90, 100), TargetsHighJson: schedule(110, 120), Units: mmol}
	tests := []struct {
		name     string
		ms       int64
		switches []*sitedb.ProfileSwitch
		units    *consts.Units
		want     *ProfileThen
	}{
		{name: "before the profile nothing is in force", ms: at(0) - 2000, units: mgdl},
		{name: "before 02:00, in mg/dL", ms: at(1), units: mgdl, want: &ProfileThen{Basal: new(0.5), Sensitivity: new(45.0), CarbRatio: new(10.0), LowTarget: new(90.0), HighTarget: new(110.0)}},
		{name: "from 02:00, in mmol/L", ms: at(3), units: mmol, want: &ProfileThen{Basal: new(0.8), Sensitivity: new(3.0), CarbRatio: new(12.0), LowTarget: new(5.5), HighTarget: new(6.7)}},
		{
			name: "a switch of 200% and no schedules of its own", ms: at(1), units: mgdl,
			switches: []*sitedb.ProfileSwitch{{OccurredAt: at(0), Multiplier: new(2.0)}},
			want:     &ProfileThen{Basal: new(1.0), Sensitivity: new(22.5), CarbRatio: new(5.0), LowTarget: new(90.0), HighTarget: new(110.0)},
		},
		{
			name: "a switch with its own carb ratios, in mg/dL", ms: at(1), units: mgdl,
			switches: []*sitedb.ProfileSwitch{{OccurredAt: at(0), CarbRatiosJson: schedule(8, 8), InsulinSensitivitiesJson: schedule(40, 40), Units: mgdl}},
			want:     &ProfileThen{Basal: new(0.5), Sensitivity: new(40.0), CarbRatio: new(8.0), LowTarget: new(90.0), HighTarget: new(110.0)},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := NewProfiles(time.UTC, []*sitedb.ProfilePreset{profile}, test.switches).At(test.ms, test.units)
			if test.want == nil {
				require.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			for name, pair := range map[string][2]*float64{"basal": {test.want.Basal, got.Basal}, "sensitivity": {test.want.Sensitivity, got.Sensitivity},
				"carb ratio": {test.want.CarbRatio, got.CarbRatio}, "low": {test.want.LowTarget, got.LowTarget}, "high": {test.want.HighTarget, got.HighTarget}} {
				require.NotNil(t, pair[1], name)
				require.InDelta(t, *pair[0], *pair[1], 0.05, name)
			}
		})
	}
}
