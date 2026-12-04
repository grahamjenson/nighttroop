package sitecollections

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/models/sitemodels"
	"nighttroop.t1d.nz/server/components/site_templ/site_data_templ"
	"nighttroop.t1d.nz/server/components/site_templ/site_reports_templ"
	"nighttroop.t1d.nz/server/siteapi/sitecollections/sitedata"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/can"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/i18n"
	"nighttroop.t1d.nz/utils/reasons"
	"nighttroop.t1d.nz/utils/settings"
	"nighttroop.t1d.nz/utils/siteseries"
	"nighttroop.t1d.nz/utils/sugarql"
)

const (
	// reviewDays is how far back the Review page looks, reviewRows the most rows of a table it reads, and reviewItems
	// the most records it lists
	reviewDays  = 14
	reviewRows  = 5000
	reviewItems = 100
	// reviewFall is how much glucose falls in 5 minutes to be falling, and reviewTrend how long before a record the
	// reading its trend is from is
	reviewFall  = 5.0
	reviewTrend = 15 * time.Minute
)

// sortedKind is whether a record's reason says what it is, and if so whether it is an intervention: a reserved
// reason, or for a temp target, an override or a profile switch, a reason or a profile's name that FromApp knows.
// The rest have no reason, or words only a person can sort.
func sortedKind(item *sitemodels.ReviewItem) (reasons.Kind, bool) {
	if item.Reason != nil && reasons.IsReserved(*item.Reason) {
		return reasons.KindOf(item.Reason), true
	}
	for _, words := range []*string{item.Reason, item.Name} {
		if words != nil && (item.Kind == "temp_target" || item.Kind == "profile_switch") {
			if reserved, ok := reasons.FromApp(*words); ok {
				return reasons.KindOf(&reserved), true
			}
		}
	}
	return reasons.Unknown, false
}

// reviewOf is what the Review page lists: the records of the last reviewDays whose reason does not say what they are,
// at most reviewItems
func reviewOf(r *http.Request, siteContext *httputils.SiteContext) (*sitemodels.Review, error) {
	now := time.Now()
	review, err := recordsOf(r, siteContext, now.AddDate(0, 0, -reviewDays).UnixMilli(), now.UnixMilli())
	if err != nil {
		return nil, err
	}
	review.Items = slices.DeleteFunc(review.Items, func(item *sitemodels.ReviewItem) bool {
		_, sorted := sortedKind(item)
		return sorted
	})
	review.Items = review.Items[:min(len(review.Items), reviewItems)]
	return review, nil
}

// recordsOf is the site's doses and carbs of the last reviewDays that a person gave, and its temp targets, overrides
// and profile switches for a time, the newest first, each with its glucose, IOB and COB then, the reason suggested
// for it and the reasons it is likely of
func recordsOf(r *http.Request, siteContext *httputils.SiteContext, since, until int64) (*sitemodels.Review, error) {
	q, ctx, live := siteContext.SiteDB.Queries(), r.Context(), false
	units, location := sitemodels.ContextUnits(siteContext), siteContext.GetSettings().Location()
	// What was known at each record: the site's one series, from an hour before the first, so a rule of the hour
	// before it has what it asks of
	start, end := time.UnixMilli(since), time.UnixMilli(until)
	series := siteseries.Before(ctx, q, end.Sub(start)+time.Hour, end, time.Now(), location)
	// What its days older than the hot days have only in their cold days, where the server deletes their rows
	cold, err := withColdDays(ctx, siteContext, series, time.Now())
	if err != nil {
		return nil, err
	}
	// The site's own settings, not those of the identity that reads the page, say what a record is of
	site := *siteContext.GetOwnSettings()
	site.Identity = settings.Settings{}
	signals := reasons.SignalsOf(site.Values())
	// item is a record as the page lists it, with the reason the signals suggest for a dose or for carbs
	item := func(kind, id string, ms int64, reason *string, options []string) (*sitemodels.ReviewItem, error) {
		at := time.UnixMilli(ms)
		item := &sitemodels.ReviewItem{Kind: kind, ID: id, OccurredAt: ms, Reason: reason, Reasons: options, Likely: []string{}, Night: reasons.IsNight(at.In(location))}
		if reading, ok := series.Last(sugarql.Glucose, at); ok {
			item.Reading = new(units.FromMGDL(reading.Value))
			// Its trend, from the reading about 15 minutes before, so one reading's noise is not a fall or a rise, or
			// from the one just before when none is as old
			before, ok := series.Last(sugarql.GlucoseReading, reading.At.Add(-reviewTrend))
			if !ok {
				before, ok = series.Last(sugarql.GlucoseReading, reading.At.Add(-time.Millisecond))
			}
			if ok {
				each5 := (reading.Value - before.Value) * float64(5*time.Minute) / float64(reading.At.Sub(before.At))
				item.Falling, item.Rising = each5 <= -reviewFall, each5 >= reviewFall
			}
		}
		if iob, ok := series.Last(sugarql.IOB, at); ok {
			item.IOB = &iob.Value
		}
		if cob, ok := series.Last(sugarql.COB, at); ok {
			item.COB = &cob.Value
		}
		if kind != "insulin" && kind != "food" {
			return item, nil
		}
		// One pass of the signals says both the reason to suggest and the reasons it is likely of
		ranked, suggested, err := signals.Rank(series, at)
		if suggested != "" {
			item.Suggested = &suggested
		}
		for _, likely := range ranked {
			if slices.Contains(options, likely) {
				item.Likely = append(item.Likely, likely)
			}
		}
		return item, err
	}
	review := &sitemodels.Review{Items: []*sitemodels.ReviewItem{}, Units: units,
		CanSave: can.IdentityAccessStore(siteContext.IdentityModel, reviewStore, can.ActionUpdate)}
	doses, err := siteseries.GivenDoses(ctx, q, since, until, reviewRows)
	if err != nil {
		return nil, err
	}
	for _, dose := range append(doses, coldRows[sitedb.InsulinDose](cold, "insulin_doses", since, until)...) {
		reviewed, err := item("insulin", dose.ID, dose.OccurredAt, dose.Reason, reasons.ForInsulin)
		if err != nil {
			return nil, err
		}
		reviewed.Units = &dose.Dose
		if dose.IsBasalInsulin != nil && *dose.IsBasalInsulin {
			reviewed.Suggested, reviewed.Likely = new(reasons.Basal), append([]string{reasons.Basal}, reviewed.Likely...)
		}
		review.Items = append(review.Items, reviewed)
	}
	food, err := q.SearchFoodIntakes(ctx, sitedb.SearchFoodIntakesParams{DateGTE: &since, DateLT: &until, IncludeDeleted: &live, Limit: reviewRows})
	if err != nil {
		return nil, err
	}
	for _, intake := range append(food, coldRows[sitedb.FoodIntake](cold, "food_intakes", since, until)...) {
		if intake.Carbs == nil || *intake.Carbs <= 0 {
			continue
		}
		reviewed, err := item("food", intake.ID, intake.OccurredAt, intake.Reason, reasons.ForCarbs)
		if err != nil {
			return nil, err
		}
		reviewed.Carbs, reviewed.Name = intake.Carbs, intake.Name
		review.Items = append(review.Items, reviewed)
	}
	targets, err := q.SearchTempTargets(ctx, sitedb.SearchTempTargetsParams{DateGTE: &since, DateLT: &until, IncludeDeleted: &live, Limit: reviewRows})
	if err != nil {
		return nil, err
	}
	for _, target := range append(targets, coldRows[sitedb.TempTarget](cold, "temp_targets", since, until)...) {
		reviewed, _ := item("temp_target", target.ID, target.OccurredAt, target.Reason, reasons.ForModes)
		reviewed.LowTarget, reviewed.HighTarget = new(units.FromMGDL(target.LowTargetMgdl)), new(units.FromMGDL(target.HighTargetMgdl))
		reviewed.DurationMinutes, reviewed.Multiplier = &target.DurationMinutes, target.InsulinNeedsScaleFactor
		review.Items = append(review.Items, reviewed)
	}
	switches, err := q.SearchProfileSwitches(ctx, sitedb.SearchProfileSwitchesParams{DateGTE: &since, DateLT: &until, IncludeDeleted: &live, Limit: reviewRows})
	if err != nil {
		return nil, err
	}
	for _, change := range append(switches, coldRows[sitedb.ProfileSwitch](cold, "profile_switches", since, until)...) {
		// A switch with no end and all the profile's insulin is a change of settings, not a mode for a time
		if change.DurationMinutes == 0 && (change.Multiplier == nil || *change.Multiplier == 1) {
			continue
		}
		reviewed, _ := item("profile_switch", change.ID, change.OccurredAt, change.Reason, reasons.ForModes)
		reviewed.Name, reviewed.DurationMinutes, reviewed.Multiplier = &change.Name, &change.DurationMinutes, change.Multiplier
		review.Items = append(review.Items, reviewed)
	}
	slices.SortStableFunc(review.Items, func(a, b *sitemodels.ReviewItem) int { return int(min(max(b.OccurredAt-a.OccurredAt, -1), 1)) })
	return review, nil
}

// reviewStore is the store whose permissions the Review page has: to search it to read the page, to update it to save
var reviewStore = (&sitedata.InsulinDosesCollection{}).GetName()

// reviewKinds are the kinds of record the Review page lists: the reasons each can have, and how one is saved on it,
// which changes nothing else of the record
var reviewKinds = map[string]struct {
	reasons []string
	save    func(ctx context.Context, siteContext *httputils.SiteContext, id string, reason *string) error
}{
	"insulin": {reasons.ForInsulin, func(ctx context.Context, c *httputils.SiteContext, id string, reason *string) error {
		_, err := c.SiteDB.Queries().UpdateInsulinDose(ctx, sitemodels.InsulinDoseToUpdate(&sitemodels.SiteInsulinDose{ID: id, Reason: reason}, c))
		return err
	}},
	"food": {reasons.ForCarbs, func(ctx context.Context, c *httputils.SiteContext, id string, reason *string) error {
		_, err := c.SiteDB.Queries().UpdateFoodIntake(ctx, sitemodels.FoodIntakeToUpdate(&sitemodels.SiteFoodIntake{ID: id, Reason: reason}, c))
		return err
	}},
	"temp_target": {reasons.ForModes, func(ctx context.Context, c *httputils.SiteContext, id string, reason *string) error {
		_, err := c.SiteDB.Queries().UpdateTempTarget(ctx, sitemodels.TempTargetToUpdate(&sitemodels.SiteTempTarget{ID: id, Reason: reason}, c))
		return err
	}},
	"profile_switch": {reasons.ForModes, func(ctx context.Context, c *httputils.SiteContext, id string, reason *string) error {
		_, err := c.SiteDB.Queries().UpdateProfileSwitch(ctx, sitemodels.ProfileSwitchToUpdate(&sitemodels.SiteProfileSwitch{ID: id, Reason: reason}, c))
		return err
	}},
}

// ReviewHandler is the Review page: the recent doses and carbs a person gave that have no reserved reason, each with
// what was known then and a reason suggested, to be given one
func ReviewHandler(w http.ResponseWriter, r *http.Request) {
	siteContext := SiteContextFor(w, r, reviewStore, can.ActionSearch)
	if siteContext == nil {
		return
	}
	review, err := reviewOf(r, siteContext)
	if herr := apiutils.ErrorFor(err, "review"); herr != nil {
		writeError(w, r, siteContext.AcceptType, herr)
		return
	}
	WriteResponse(w, r, siteContext, http.StatusOK, review, site_data_templ.Review(review), true)
}

// ReviewReasonHandler gives a dose or carbs a reserved reason, one of those its kind can have, from the Review page:
// the reason as JSON or a form's. The record then is no longer on the page.
func ReviewReasonHandler(w http.ResponseWriter, r *http.Request) {
	siteContext := SiteContextFor(w, r, reviewStore, can.ActionUpdate)
	if siteContext == nil {
		return
	}
	kind, id := chi.URLParam(r, "kind"), chi.URLParam(r, "id")
	// The page sends reason, a button's, or more, the menu's. An API client sends reason.
	given := sitemodels.ReviewReason{Reason: cmp.Or(r.FormValue("reason"), r.FormValue("more"))}
	if given.Reason == "" {
		_ = json.NewDecoder(r.Body).Decode(&given)
	}
	kindOf, ok := reviewKinds[kind]
	if !ok {
		writeError(w, r, siteContext.AcceptType, apiutils.ErrNotFound)
		return
	}
	if !slices.Contains(kindOf.reasons, given.Reason) {
		writeError(w, r, siteContext.AcceptType, apiutils.ErrConstraintCheckFailedWithHint(i18n.NewError("errors.data.review_reason")))
		return
	}
	err := kindOf.save(r.Context(), siteContext, id, &given.Reason)
	if herr := apiutils.ErrorFor(err, "review"); herr != nil {
		writeError(w, r, siteContext.AcceptType, herr)
		return
	}
	// The page again, without the record: its day's heading and its group go with it, and the next record comes in
	review, err := reviewOf(r, siteContext)
	if herr := apiutils.ErrorFor(err, "review"); herr != nil {
		writeError(w, r, siteContext.AcceptType, herr)
		return
	}
	WriteResponse(w, r, siteContext, http.StatusOK, given, site_data_templ.ReviewTagged(review, given.Reason), false)
}

// InterventionsHandler is the Interventions report of a day, week, fortnight or month, as the AGP report is, by an id
// as fortnight-2026-01-31, the fortnight to today when it has none: the records in it whose reason is an
// intervention, counted by day beside the day's time in range and by hour of the day, each with what was known then
// and the intervention before it
func InterventionsHandler(w http.ResponseWriter, r *http.Request) {
	siteContext := SiteContextFor(w, r, reviewStore, can.ActionSearch)
	if siteContext == nil {
		return
	}
	period, report, herr := interventionsOf(r, siteContext, chi.URLParam(r, "id"))
	if herr != nil {
		writeError(w, r, siteContext.AcceptType, herr)
		return
	}
	WriteResponse(w, r, siteContext, http.StatusOK, report, site_reports_templ.Interventions(period, report), true)
}

// interventionsOf is the Interventions report of the period the id names, the fortnight to today when it is "", and
// the period, for its page and for the printable report
func interventionsOf(r *http.Request, siteContext *httputils.SiteContext, id string) (*sitemodels.SiteSummaryPeriod, *sitemodels.Interventions, *apiutils.HTTPError) {
	now, location := time.Now(), siteContext.GetSiteTimezone()
	id = cmp.Or(id, "fortnight-"+sitedata.LocalDate(now, location, 0))
	if period, _, _ := strings.Cut(id, "-"); !slices.Contains(sitemodels.InterventionPeriods, period) {
		return nil, nil, &apiutils.HTTPError{Status: http.StatusNotFound, Message: "Not found: the id is fortnight or month and a date, like fortnight-2026-01-31"}
	}
	row, rows, err := sitedata.SummaryReport(r.Context(), siteContext.SiteDB.Queries(), siteContext, id, now)
	if notFound := (*apiutils.HTTPError)(nil); errors.As(err, &notFound) {
		return nil, nil, notFound
	}
	summaries, herr := apiutils.Searched(rows, err, "summary_daily", apiutils.WithContext(sitemodels.SummaryDailyFromDB, siteContext))
	if herr != nil {
		return nil, nil, herr
	}
	period := sitemodels.SummaryPeriodFromDB(row, siteContext)
	until := min(row.EndAt, now.UnixMilli())
	records, err := recordsOf(r, siteContext, row.StartAt, until)
	if herr := apiutils.ErrorFor(err, "review"); herr != nil {
		return nil, nil, herr
	}
	report := &sitemodels.Interventions{Period: row.Period, Start: row.StartAt, End: row.EndAt, Units: records.Units,
		TimeInRange: period.TimeInRange, Items: []*sitemodels.ReviewItem{}}
	// Each of its days to today, as a day in the future has nothing yet
	days := map[string]*sitemodels.InterventionDay{}
	for at := time.UnixMilli(row.StartAt).In(location); at.UnixMilli() < until; at = at.AddDate(0, 0, 1) {
		day := &sitemodels.InterventionDay{Date: at.Format(time.DateOnly)}
		days[day.Date], report.Days = day, append(report.Days, day)
	}
	for _, summary := range summaries {
		if day := days[summary.Date]; day != nil {
			day.TimeInRange = summary.TimeInRange
		}
	}
	// What the profiles had in force: at each intervention, and through the period's last day for its hours
	defaults, switches, err := siteContext.SiteDB.Queries().SummaryProfiles(r.Context(), sitedb.SummaryProfilesParams{Since: row.StartAt, Until: until, Limit: reviewRows})
	if herr := apiutils.ErrorFor(err, "review profiles"); herr != nil {
		return nil, nil, herr
	}
	profiles := sitemodels.NewProfiles(location, defaults, switches)
	lastDay := time.UnixMilli(row.StartAt).In(location)
	if len(report.Days) > 0 {
		lastDay, _ = time.ParseInLocation(time.DateOnly, report.Days[len(report.Days)-1].Date, location)
	}
	for hour := range int64(24) {
		at := time.Date(lastDay.Year(), lastDay.Month(), lastDay.Day(), int(hour), 0, 0, 0, location)
		report.Hours = append(report.Hours, &sitemodels.InterventionHour{Hour: hour, Profile: profiles.At(at.UnixMilli(), records.Units)})
	}
	// The oldest first, so each knows the meal before it, and follow the one before it
	var interventions []*sitemodels.ReviewItem
	var meal *sitemodels.ReviewItem
	for _, item := range slices.Backward(records.Items) {
		kind, sorted := sortedKind(item)
		if !sorted {
			report.Unsorted++
		}
		if isMeal(item) {
			meal = item
		}
		if kind != reasons.Low && kind != reasons.High {
			continue
		}
		item.Intervention = new(string(kind))
		if meal != nil && item.OccurredAt-meal.OccurredAt <= sitemodels.MealBefore.Milliseconds() {
			item.MealMinutes = sitemodels.MsToMinutes(new(item.OccurredAt - meal.OccurredAt))
		}
		item.Profile = profiles.At(item.OccurredAt, records.Units)
		interventions = append(interventions, item)
		at := time.UnixMilli(item.OccurredAt).In(location)
		day, hour := days[at.Format(time.DateOnly)], report.Hours[at.Hour()]
		if day == nil {
			continue
		}
		if kind == reasons.Low {
			report.Low, hour.Low, day.Low = report.Low+1, hour.Low+1, day.Low+1
		} else {
			report.High, hour.High, day.High = report.High+1, hour.High+1, day.High+1
		}
		report.Items = append(report.Items, item)
	}
	slices.Reverse(report.Items)
	if err := countAlarms(r.Context(), siteContext, report, location); err != nil {
		return nil, nil, apiutils.ErrorFor(err, "alarm events")
	}
	if err := follow(interventions, time.UnixMilli(row.StartAt), time.UnixMilli(until), location); err != nil {
		return nil, nil, apiutils.ErrorFor(err, "review")
	}
	// The places know the intervention before each, so are found after
	report.Places = sitemodels.PlacesOf(report.Items, location)
	return period, report, nil
}

// countAlarms counts, in the report and in its days and hours, the alarms of the identity that started and the
// snoozes it made: each alarm transition from inactive (by its rule), and each snooze transition to snoozed. Each day
// is its own read, as one read gives only the newest transitions and a day's repeats are many. The alarms DB keeps a
// transition 90 days, so a day before that counts none.
func countAlarms(ctx context.Context, siteContext *httputils.SiteContext, report *sitemodels.Interventions, location *time.Location) error {
	q, siteID, identityID := siteContext.ControlDB.Alarms.Queries, siteContext.SiteID, &siteContext.IdentityModel.ID
	for _, day := range report.Days {
		start, _ := time.ParseInLocation(time.DateOnly, day.Date, location)
		from, to := start.UnixMilli(), start.AddDate(0, 0, 1).UnixMilli()
		started, err := db.AlarmTransitions(ctx, q, siteID, from, to, identityID, reviewRows)
		if err != nil {
			return err
		}
		snoozes, err := db.SnoozeTransitions(ctx, q, siteID, from, to, identityID, reviewRows)
		if err != nil {
			return err
		}
		for _, row := range started {
			if row.Reason == string(alarms.ByRule) && row.State != string(alarms.Inactive) {
				hour := report.Hours[time.UnixMilli(row.OccurredAt).In(location).Hour()]
				report.Alarms, hour.Alarms, day.Alarms = report.Alarms+1, hour.Alarms+1, day.Alarms+1
			}
		}
		for _, row := range snoozes {
			if row.State == string(alarms.Asleep) {
				hour := report.Hours[time.UnixMilli(row.OccurredAt).In(location).Hour()]
				report.Snoozes, hour.Snoozes, day.Snoozes = report.Snoozes+1, hour.Snoozes+1, day.Snoozes+1
			}
		}
	}
	return nil
}

// follow gives each intervention, the oldest first, the one before it when it follows that one: when the chain rule
// of what the two were against is true at its time. The rules are asked of a series that has each intervention as an
// intervention event of what it was against.
func follow(interventions []*sitemodels.ReviewItem, start, end time.Time, location *time.Location) error {
	rules, reach := map[string]sugarql.Query{}, time.Duration(0)
	for _, rule := range sugarql.ChainRules {
		back, _, err := sugarql.Reach(rule.Query, nil)
		if err != nil {
			return err
		}
		rules[rule.Name], reach = rule.Query, max(reach, back)
	}
	// A series is of 31 days at most, the newest, and a month with a clock change is longer: the series before ends
	// where an intervention has all that the rules reach back to
	for to := end; ; {
		series := sugarql.New(start, to, location)
		for _, item := range interventions {
			series.Add(sugarql.Intervention, time.UnixMilli(item.OccurredAt), 1, "against", *item.Intervention)
		}
		for n, item := range interventions[min(1, len(interventions)):] {
			before := interventions[n]
			follows, err := series.At(rules[*item.Intervention+"_after_"+*before.Intervention], time.UnixMilli(item.OccurredAt), nil)
			if err != nil {
				return err
			}
			if follows {
				item.Previous, item.PreviousMinutes = before.Intervention, sitemodels.MsToMinutes(new(item.OccurredAt-before.OccurredAt))
			}
		}
		if !series.From().After(start) {
			return nil
		}
		to = series.From().Add(reach)
	}
}

// isMeal is whether a dose or carbs were for a meal: its reason is meal, or it has no reserved reason and the site
// suggests meal for it
func isMeal(item *sitemodels.ReviewItem) bool {
	if item.Reason != nil && reasons.IsReserved(*item.Reason) {
		return *item.Reason == reasons.Meal
	}
	return item.Suggested != nil && *item.Suggested == reasons.Meal
}
