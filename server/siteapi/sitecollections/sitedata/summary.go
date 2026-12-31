package sitedata

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/a-h/templ"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/events"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/models/sitemodels"
	"nighttroop.t1d.nz/server/components/site_templ/site_summary_templ"
	"nighttroop.t1d.nz/server/siteapi/siteapiutils"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/glucose"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/limits"
	"nighttroop.t1d.nz/utils/siteseries"
)

type SummaryCollection struct{}

// ////
// Shared
// ////
func (s *SummaryCollection) GetName() string {
	return "summary"
}

// GetRoute is where the collection is in its URL
func (s *SummaryCollection) GetRoute() string {
	return "summary"
}

// defaultHours is how far back the summary goes when the request does not say, as when a site is signed in to
const defaultHours = 6

// maxRows caps each list at a week of readings five minutes apart
const maxRows = 7 * 24 * 12

// maxDevices caps how many devices' latest statuses are shown
const maxDevices = 20

// maxTempTargetMinutes and maxTempBasalMinutes are the longest the site takes, so one still running is looked for
var maxTempTargetMinutes, maxTempBasalMinutes = maxMinutes("temp_targets.DurationMinutes"), maxMinutes("temp_basals.DurationMinutes")

// maxMinutes is the most of a column of minutes the site takes
func maxMinutes(column string) int64 {
	limit, _ := limits.Of(column)
	return int64(*limit.Max)
}

// Watches is whether a change is to something the summary shows, so its events stream tells the summary page to update.
// An alarm is the identity's own, as the stream sends an identity only its own.
func (s *SummaryCollection) Watches(event events.Event, _ *httputils.SiteContext) bool {
	switch event.Model.(type) {
	case *sitedb.GlucoseReading, *sitedb.InsulinDose, *sitedb.FoodIntake, *sitedb.TempTarget, *sitedb.TempBasal,
		*sitedb.DeviceReport, *sitedb.ProfileSwitch, *sitedb.ProfilePreset,
		*sitedb.EventGroupsBundle, *sitedb.ProfilePresetBundle, *db.IdentityAlarm:
		return true
	}
	return false
}

func (s *SummaryCollection) ToModel(row *sitemodels.Summary, siteContext *httputils.SiteContext) *sitemodels.Summary {
	if row == nil {
		return nil
	}
	return row
}

func (s *SummaryCollection) SearchRows(ctx context.Context, collectionTx *siteapiutils.CollectionTx, query *apiutils.Query, siteContext *httputils.SiteContext) ([]*sitemodels.Summary, error) {

	hours := int64(defaultHours)
	if query.Hours != nil {
		hours = *query.Hours
	}
	summary, err := getSummary(ctx, collectionTx, hours, siteContext)
	if err != nil {
		return nil, err
	}
	return []*sitemodels.Summary{summary}, nil
}

func (s *SummaryCollection) SearchHTMXResponse(models []*sitemodels.Summary, query *apiutils.Query) templ.Component {
	if len(models) == 0 {
		return nil
	}
	model := models[0]
	return site_summary_templ.Summary(model)
}

func (s *SummaryCollection) GetRow(ctx context.Context, collectionTx *siteapiutils.CollectionTx, id string, siteContext *httputils.SiteContext) (*sitemodels.Summary, error) {
	return getSummary(ctx, collectionTx, defaultHours, siteContext)
}

func (s *SummaryCollection) GetHTMXResponse(model *sitemodels.Summary) templ.Component {
	return site_summary_templ.Summary(model)
}

func getSummary(ctx context.Context, tx *siteapiutils.CollectionTx, hours int64, siteContext *httputils.SiteContext) (*sitemodels.Summary, *apiutils.HTTPError) {
	q, err := tx.Site()
	if err != nil {
		return nil, apiutils.ErrInternalServerError
	}
	since := time.Now().Add(-time.Duration(hours) * time.Hour).UnixMilli()
	summary := &sitemodels.Summary{Hours: hours, Since: since, Units: sitemodels.ContextUnits(siteContext)}
	glucose := siteContext.GetSettings().GetRange()
	summary.RangeLow = summary.Units.FromMGDL(float64(glucose.LowMgdl))
	summary.RangeHigh = summary.Units.FromMGDL(float64(glucose.HighMgdl))
	summary.RangeUrgentLow = summary.Units.FromMGDL(float64(glucose.UrgentLowMgdl))
	summary.RangeUrgentHigh = summary.Units.FromMGDL(float64(glucose.UrgentHighMgdl))
	// A false IncludeDeleted leaves out deleted rows in these searches
	excludeDeleted := false

	var herr *apiutils.HTTPError
	readings, err := cleanGlucoseReadings(ctx, q, since, nil, siteContext)
	if err != nil {
		slog.ErrorContext(ctx, "Error searching summary glucose readings", "error", err)
		return nil, apiutils.ErrInternalServerError
	}
	summary.GlucoseReadings = readings[:min(len(readings), maxRows)]
	if summary.CurrentGlucose, err = currentGlucose(ctx, q, since, readings, siteContext); err != nil {
		slog.ErrorContext(ctx, "Error finding summary current glucose", "error", err)
		return nil, apiutils.ErrInternalServerError
	}
	doses, err := q.SearchInsulinDoses(ctx, sitedb.SearchInsulinDosesParams{DateGTE: &since, IncludeDeleted: &excludeDeleted, Limit: maxRows})
	if summary.InsulinDoses, herr = apiutils.Searched(doses, err, "summary insulin doses", sitemodels.InsulinDoseFromDB); herr != nil {
		return nil, herr
	}
	food, err := q.SearchFoodIntakes(ctx, sitedb.SearchFoodIntakesParams{DateGTE: &since, IncludeDeleted: &excludeDeleted, Limit: maxRows})
	if summary.FoodIntakes, herr = apiutils.Searched(food, err, "summary food intakes", sitemodels.FoodIntakeFromDB); herr != nil {
		return nil, herr
	}
	// Each food is given over its treatment's duration, as AAPS's extended carbs are
	durations, err := q.FoodIntakeDurations(ctx, sitedb.FoodIntakeDurationsParams{Since: since, Limit: maxRows})
	if err != nil {
		slog.ErrorContext(ctx, "Error finding summary food durations", "error", err)
		return nil, apiutils.ErrInternalServerError
	}
	for _, f := range summary.FoodIntakes {
		if i := slices.IndexFunc(durations, func(d *sitedb.FoodIntakeDurationsRow) bool { return d.FoodIntakeID == f.ID }); i >= 0 {
			f.DurationMinutes = &durations[i].DurationMinutes
		}
	}
	targets, err := q.SearchTempTargets(ctx, sitedb.SearchTempTargetsParams{DateGTE: &since, IncludeDeleted: &excludeDeleted, Limit: maxRows})
	if summary.TempTargets, herr = apiutils.Searched(targets, err, "summary temp targets", apiutils.WithContext(sitemodels.TempTargetFromDB, siteContext)); herr != nil {
		return nil, herr
	}
	basals, err := q.SearchTempBasals(ctx, sitedb.SearchTempBasalsParams{DateGTE: &since, IncludeDeleted: &excludeDeleted, Limit: maxRows})
	if summary.TempBasals, herr = apiutils.Searched(basals, err, "summary temp basals", sitemodels.TempBasalFromDB); herr != nil {
		return nil, herr
	}

	devices, err := q.RecentDeviceNames(ctx, sitedb.RecentDeviceNamesParams{Since: since, Limit: maxDevices})
	if err != nil {
		slog.ErrorContext(ctx, "Error searching summary devices", "error", err)
		return nil, apiutils.ErrInternalServerError
	}
	summary.DeviceStatuses = []*sitemodels.SiteDeviceStatus{}
	for _, device := range devices {
		reports, err := q.DeviceReportsForDevice(ctx, sitedb.DeviceReportsForDeviceParams{Device: device, Limit: 1})
		latest, herr := apiutils.Searched(reports, err, "summary device statuses", sitemodels.DeviceStatusFromDB)
		if herr != nil {
			return nil, herr
		}
		summary.DeviceStatuses = append(summary.DeviceStatuses, latest...)
	}
	loop, err := q.GetLatestDeviceReportWithPWDInformation(ctx)
	if summary.Loop, herr = apiutils.Found(loop, err, "summary loop status", sitemodels.DeviceStatusFromDB); herr != nil {
		return nil, herr
	}
	if herr = addMinutes(ctx, q, summary, siteContext); herr != nil {
		return nil, herr
	}
	if herr = addDays(ctx, q, summary, siteContext); herr != nil {
		return nil, herr
	}
	if herr = addChanges(ctx, q, summary); herr != nil {
		return nil, herr
	}
	alarms, err := siteContext.ControlDB.IdentityAlarms(ctx, siteContext.SiteID, siteContext.IdentityModel.ID, true, time.Now().UnixMilli())
	if summary.Alarms, herr = apiutils.Searched(alarms, err, "summary alarms", apiutils.WithContext((&AlarmsCollection{}).ToModel, siteContext)); herr != nil {
		return nil, herr
	}
	return summary, addAlarmPeriods(ctx, q, summary, siteContext)
}

// addAlarmPeriods finds each kind of alarm's periods from the summary's start. Those of an alarm the identity has on
// are what the checker found: each time its alarm machine was active, from the alarm transitions of the identity's
// alarming workflows, read once
// for all the alarms. Those of an alarm that is off are when its rule, with the identity's settings, would have been
// true, all asked of one series, which reads each metric once, and only if a rule asks of it.
func addAlarmPeriods(ctx context.Context, q *sitedb.Queries, summary *sitemodels.Summary, siteContext *httputils.SiteContext) *apiutils.HTTPError {
	now, values := time.Now(), siteContext.GetSettings().Values()
	series := siteseries.Last(ctx, q, now.Sub(time.UnixMilli(summary.Since)), now, siteContext.GetSiteTimezone())
	summary.AlarmPeriods = []sitemodels.SummaryAlarmPeriods{}
	// A state that started before the summary's start can last into it, as a snooze can
	recorded, err := siteContext.ControlDB.AlarmTransitions(ctx, siteContext.SiteID, summary.Since-alarms.MaxSnooze.Milliseconds(), now.UnixMilli(), &siteContext.IdentityModel.ID, maxRows)
	if err != nil {
		slog.ErrorContext(ctx, "Error finding the summary's alarm transitions", "error", err)
		return apiutils.ErrInternalServerError
	}
	for _, alarm := range alarms.Every(values) {
		kind := sitemodels.SummaryAlarmPeriods{Type: string(alarm.Type()), Urgent: alarm.Type().Level() == alarms.Urgent, Enabled: alarms.TurnedOn(values, alarm.Type())}
		if kind.Enabled {
			kind.Periods = recordedPeriods(recorded, alarm, summary.Since, now.UnixMilli())
		} else if battery, ok := alarm.(alarms.DeviceBatteryAlarm); !ok || battery.Device != "" {
			// With no device chosen there is nothing for the device battery alarm to check
			periods, err := series.Periods(alarm.Rule(), alarm.Vars())
			if err != nil {
				slog.ErrorContext(ctx, "Error finding the summary's alarm periods", "alarm", alarm.Type(), "error", err)
				return apiutils.ErrInternalServerError
			}
			for _, period := range periods {
				kind.Periods = append(kind.Periods, sitemodels.SummaryAlarmPeriod{From: period.From.UnixMilli(), To: period.To.UnixMilli(),
					Quiet: []sitemodels.SummaryAlarmQuiet{}, Snoozed: []sitemodels.SummaryAlarmSnooze{}})
			}
		}
		if len(kind.Periods) > 0 {
			summary.AlarmPeriods = append(summary.AlarmPeriods, kind)
		}
	}
	return nil
}

// recordedPeriods are the times an alarm's machine was active from since until now, in ms, the oldest first, from an
// identity's alarm transitions, the newest first: each from when it went from inactive until it went back, or now.
// The parts of a period it was quiet or snoozed for are the times its machine was in that state.
func recordedPeriods(recorded []*db.AlarmTransition, alarm alarms.Alarm, since, now int64) []sitemodels.SummaryAlarmPeriod {
	periods := []sitemodels.SummaryAlarmPeriod{}
	for _, transition := range slices.Backward(recorded) {
		from, to := max(transition.OccurredAt, since), now
		if transition.EndedAt != nil {
			to = min(*transition.EndedAt, now)
		}
		state := alarms.State(transition.State)
		if transition.AlarmType != string(alarm.Type()) || !state.Active() || from >= to {
			continue
		}
		// A state that follows another active one is of the same period
		last := len(periods) - 1
		if last >= 0 && periods[last].To == from {
			periods[last].To = to
		} else {
			periods, last = append(periods, sitemodels.SummaryAlarmPeriod{From: from, To: to, Quiet: []sitemodels.SummaryAlarmQuiet{}, Snoozed: []sitemodels.SummaryAlarmSnooze{}}), last+1
		}
		switch state {
		case alarms.Quiet:
			periods[last].Quiet = append(periods[last].Quiet, sitemodels.SummaryAlarmQuiet{From: from, To: to, By: string(alarm.QuietedBy())})
		case alarms.Snoozed:
			periods[last].Snoozed = append(periods[last].Snoozed, sitemodels.SummaryAlarmSnooze{From: from, To: to})
		}
	}
	return periods
}

// maxCGMRows caps the CGM readings the current glucose is cleaned from at trendLookback of them each minute from three
// sources
const maxCGMRows = 3 * 15

// currentGlucose is the newest CGM reading from since, and not dated more than consts.MaxFutureReading ahead, cleaned with the CGM readings trendLookback before it, so its
// change is since the CGM's reading before and not a finger stick's. With no CGM reading from since, it is the newest
// of the readings, as a meter's.
func currentGlucose(ctx context.Context, q *sitedb.Queries, since int64, readings []*sitemodels.SiteCleanGlucoseReading, siteContext *httputils.SiteContext) (*sitemodels.SiteCleanGlucoseReading, error) {
	rows, err := q.CGMReadingsBefore(ctx, sitedb.CGMReadingsBeforeParams{End: time.Now().Add(consts.MaxFutureReading).UnixMilli(),
		Minutes: int64(trendLookback.Minutes()), Limit: maxCGMRows})
	if err != nil {
		return nil, err
	}
	if cgm := glucose.CleanReadings(rows); len(cgm) > 0 && cgm[0].Row.OccurredAt >= since {
		return cleanGlucoseReadingFromDB(cgm[0], siteContext), nil
	}
	if len(readings) > 0 {
		return readings[0], nil
	}
	return nil, nil
}

// addMinutes works out the targets and basal in force each minute of the summary. A profile sent without its own
// timezone is read in the site's, as the daily summaries are, not the viewer's.
func addMinutes(ctx context.Context, q *sitedb.Queries, summary *sitemodels.Summary, siteContext *httputils.SiteContext) (herr *apiutils.HTTPError) {
	summary.Minutes, herr = summaryMinutes(ctx, q, summary.Since, time.Now().UnixMilli(), summary.Units, siteContext.GetSiteTimezone(), siteContext, summary.TempTargets, summary.TempBasals)
	return herr
}

// summaryMinutes are the targets and basal in force each minute from since until until, in location's time, from the
// profiles, profile switches, temp targets and temp basals in force through it. The temp targets and basals from since
// are given. Of those that started before it only the newest of each is looked up, as it replaced the ones before it,
// so a loop's week of temp basals is not read for one of them; without a site context only the basal is wanted, so an
// earlier temp target is not. Each temp basal given gets its ScheduledBasal, and a suspend of 0 minutes its ResumedAt.
func summaryMinutes(ctx context.Context, q *sitedb.Queries, since, until int64, units *consts.Units, location *time.Location, siteContext *httputils.SiteContext, targets []*sitemodels.SiteTempTarget, basals []*sitemodels.SiteTempBasal) ([]sitemodels.SummaryMinute, *apiutils.HTTPError) {
	excludeDeleted := false
	defaults, switches, err := q.SummaryProfiles(ctx, sitedb.SummaryProfilesParams{Since: since, Until: until, Limit: maxRows})
	if err != nil {
		slog.ErrorContext(ctx, "Error searching summary profiles and profile switches", "error", err)
		return nil, apiutils.ErrInternalServerError
	}
	targetsSince, basalsSince, before := since-maxTempTargetMinutes*60_000, since-maxTempBasalMinutes*60_000, since-1
	var earlier []*sitemodels.SiteTempTarget
	if siteContext != nil {
		earlierTargets, err := q.SearchTempTargets(ctx, sitedb.SearchTempTargetsParams{DateGTE: &targetsSince, DateLTE: &before, IncludeDeleted: &excludeDeleted, Limit: 1})
		var herr *apiutils.HTTPError
		if earlier, herr = apiutils.Searched(earlierTargets, err, "summary temp targets", apiutils.WithContext(sitemodels.TempTargetFromDB, siteContext)); herr != nil {
			return nil, herr
		}
	}
	earlierBasals, err := q.SearchTempBasals(ctx, sitedb.SearchTempBasalsParams{DateGTE: &basalsSince, DateLTE: &before, IncludeDeleted: &excludeDeleted, Limit: 1})
	earlierBasal, herr := apiutils.Searched(earlierBasals, err, "summary temp basals", sitemodels.TempBasalFromDB)
	if herr != nil {
		return nil, herr
	}
	profiles := sitemodels.NewProfiles(location, defaults, switches)
	// The temp basals from since are shown with their rate and percent at their start
	for _, b := range basals {
		b.ScheduledBasal = profiles.BasalAt(b.OccurredAt)
	}
	allBasals := append(earlierBasal, basals...)
	if err := sitemodels.EndSuspends(ctx, q, until, allBasals); err != nil {
		slog.ErrorContext(ctx, "Error searching summary Resume Pump events", "error", err)
		return nil, apiutils.ErrInternalServerError
	}
	return profiles.Minutes(since, until, units, append(earlier, targets...), allBasals), nil
}

// addDays is today so far, yesterday, last week and last month, as days from midnight in the site's timezone: today
// built up to now, and the others from their summaries, or built when those are not yet built
func addDays(ctx context.Context, q *sitedb.Queries, summary *sitemodels.Summary, siteContext *httputils.SiteContext) *apiutils.HTTPError {
	now, location := time.Now(), siteContext.GetSiteTimezone()
	today, yesterday := LocalDate(now, location, 0), LocalDate(now, location, -1)
	todayRow, err := buildSummaryDaily(ctx, q, siteContext, today, now.UnixMilli())
	if err != nil {
		slog.ErrorContext(ctx, "Error building the summary's today", "error", err)
		return apiutils.ErrInternalServerError
	}
	yesterdayRow, err := buildSummaryDaily(ctx, q, siteContext, yesterday, now.UnixMilli())
	if err != nil {
		slog.ErrorContext(ctx, "Error finding the summary's yesterday", "error", err)
		return apiutils.ErrInternalServerError
	}
	summary.Today, summary.Yesterday = sitemodels.SummaryDayFromPeriod(todayRow), sitemodels.SummaryDayFromPeriod(yesterdayRow)
	summary.Today.End = now.UnixMilli()
	for period, day := range map[string]*sitemodels.SummaryDay{"week": &summary.LastWeek, "fortnight": &summary.LastFortnight, "month": &summary.LastMonth} {
		row, err := builtSummaryPeriod(ctx, q, siteContext, period, LastPeriodStart(period, now, location, siteContext.GetSiteWeekStartDay()), now)
		if err != nil {
			slog.ErrorContext(ctx, "Error finding the summary's last "+period, "error", err)
			return apiutils.ErrInternalServerError
		}
		*day = sitemodels.SummaryDayFromPeriod(row)
	}
	return nil
}

// addChanges finds when the latest CGM sensor was started or changed, and when the pump site was last changed, each an
// event group of that type
func addChanges(ctx context.Context, q *sitedb.Queries, summary *sitemodels.Summary) *apiutils.HTTPError {
	latest := func(groupTypes ...string) (*int64, *apiutils.HTTPError) {
		var at *int64
		for _, groupType := range groupTypes {
			groups, err := q.GetEventGroupOfTypeWithoutJoins(ctx, sitedb.GetEventGroupOfTypeWithoutJoinsParams{GroupType: groupType, Limit: 1})
			if err != nil {
				slog.ErrorContext(ctx, "Error finding the summary's latest "+groupType, "error", err)
				return nil, apiutils.ErrInternalServerError
			}
			if len(groups) > 0 && (at == nil || groups[0].OccurredAt > *at) {
				at = &groups[0].OccurredAt
			}
		}
		return at, nil
	}
	var herr *apiutils.HTTPError
	if summary.SensorStartedAt, herr = latest("Sensor Start", "Sensor Change"); herr != nil {
		return herr
	}
	summary.SiteChangedAt, herr = latest("Site Change")
	return herr
}
