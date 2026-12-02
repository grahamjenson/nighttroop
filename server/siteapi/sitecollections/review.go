package sitecollections

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/models/nightscoutmodels"
	"nighttroop.t1d.nz/models/sitemodels"
	"nighttroop.t1d.nz/server/components/site_templ/site_data_templ"
	"nighttroop.t1d.nz/server/components/site_templ/site_reports_templ"
	"nighttroop.t1d.nz/server/siteapi/sitecollections/sitedata"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/can"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/i18n"
	"nighttroop.t1d.nz/utils/reasons"
	"nighttroop.t1d.nz/utils/sugarql"
)

const (
	// reviewDays is how far back the Review page looks, reviewRows the most rows of a table it reads, and reviewItems
	// the most records it lists
	reviewDays  = 14
	reviewRows  = 5000
	reviewItems = 100
	// reviewNear is how near a glucose reading or a loop's report is to a record to be its own, and reviewFall how
	// much glucose falls in 5 minutes to be falling
	reviewNear = 15 * time.Minute
	reviewFall = 5.0
	// reviewTrend is how long before a reading the reading its trend is from is
	reviewTrend = 15 * time.Minute
)

// nearest is the index of the time nearest to at in times, which are the newest first, or -1 when none is within
// reviewNear
func nearest(times []int64, at int64) int {
	i := sort.Search(len(times), func(i int) bool { return times[i] <= at })
	best := -1
	for _, candidate := range []int{i - 1, i} {
		if candidate >= 0 && candidate < len(times) && abs(times[candidate]-at) <= reviewNear.Milliseconds() &&
			(best < 0 || abs(times[candidate]-at) < abs(times[best]-at)) {
			best = candidate
		}
	}
	return best
}

func abs(n int64) int64 { return max(n, -n) }

// byLoop is whether a loop gave a dose, not a person: Loop's are sent as automatic, AAPS's with the type SMB, and
// Trio's and iAPS's as an SMB treatment, which smbs has the doses of
func byLoop(dose *sitedb.InsulinDose, smbs map[string]bool) bool {
	return smbs[dose.ID] || (dose.DoseType != nil && strings.EqualFold(*dose.DoseType, "SMB")) || (dose.Automatic != nil && *dose.Automatic)
}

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
// and profile switches for a time, the newest first, each with its glucose, IOB and COB then and the reason suggested
// for it
func recordsOf(r *http.Request, siteContext *httputils.SiteContext, since, until int64) (*sitemodels.Review, error) {
	q, ctx, live := siteContext.SiteDB.Queries(), r.Context(), false
	// A glucose reading and a loop's report each 5 minutes, from two of each, for each of the days
	near := max(reviewRows, (until-since)/(24*time.Hour).Milliseconds()*600)
	doses, err := q.SearchInsulinDoses(ctx, sitedb.SearchInsulinDosesParams{DateGTE: &since, DateLT: &until, IncludeDeleted: &live, Limit: reviewRows})
	if err != nil {
		return nil, err
	}
	food, err := q.SearchFoodIntakes(ctx, sitedb.SearchFoodIntakesParams{DateGTE: &since, DateLT: &until, IncludeDeleted: &live, Limit: reviewRows})
	if err != nil {
		return nil, err
	}
	groups, err := q.GetEventGroupOfTypeWithoutJoins(ctx, sitedb.GetEventGroupOfTypeWithoutJoinsParams{GroupType: string(nightscoutmodels.SMB), Limit: reviewRows})
	if err != nil {
		return nil, err
	}
	smbs := map[string]bool{}
	for _, group := range groups {
		if group.InsulinDoseID != nil {
			smbs[*group.InsulinDoseID] = true
		}
	}
	// The site changes and cannula fills, which a small dose just after is the prime of
	var changes []int64
	for _, changed := range []nightscoutmodels.TreatmentEventType{nightscoutmodels.SiteChange, nightscoutmodels.CannulaFill} {
		groups, err := q.GetEventGroupOfTypeWithoutJoins(ctx, sitedb.GetEventGroupOfTypeWithoutJoinsParams{GroupType: string(changed), Limit: reviewItems})
		if err != nil {
			return nil, err
		}
		for _, group := range groups {
			changes = append(changes, group.OccurredAt)
		}
	}
	// What was known then: the glucose and the loop's reports of the same days, the newest first
	glucose, err := q.SearchGlucoseReadings(ctx, sitedb.SearchGlucoseReadingsParams{DateGTE: &since, DateLT: &until, Limit: near})
	if err != nil {
		return nil, err
	}
	reports, err := q.DeviceReportsLoopBetween(ctx, sitedb.DeviceReportsLoopBetweenParams{Start: since, End: until, Limit: near})
	if err != nil {
		return nil, err
	}
	glucoseAt, reportAt, doseAt, given := make([]int64, len(glucose)), make([]int64, len(reports)), []int64{}, []float64{}
	for i, reading := range glucose {
		glucoseAt[i] = reading.OccurredAt
	}
	for i, report := range reports {
		reportAt[i] = report.OccurredAt
	}
	// Only what a person gave is insulin to the rules: a loop's own doses are not a meal's
	for _, dose := range doses {
		if !byLoop(dose, smbs) {
			doseAt, given = append(doseAt, dose.OccurredAt), append(given, dose.Dose)
		}
	}
	low, high := siteContext.GetSiteRangeMgdl()
	units, location := sitemodels.ContextUnits(siteContext), siteContext.GetSettings().Location()
	// What the rules that suggest a reason are asked of: what a person gave, the site changes, the glucose and the
	// carbs a loop had on board, each at its own time
	series := sugarql.New(time.UnixMilli(since), time.UnixMilli(until), location)
	for n, at := range doseAt {
		series.Add(sugarql.Insulin, time.UnixMilli(at), given[n])
	}
	for _, intake := range food {
		if intake.Carbs != nil && *intake.Carbs > 0 {
			series.Add(sugarql.Carbs, time.UnixMilli(intake.OccurredAt), *intake.Carbs)
		}
	}
	for _, changed := range changes {
		series.Add(sugarql.SiteChange, time.UnixMilli(changed), 1)
	}
	for _, reading := range glucose {
		series.Set(sugarql.GlucoseReading, time.UnixMilli(reading.OccurredAt), reading.Mgdl)
	}
	for _, report := range reports {
		if report.LoopCob != nil {
			series.Set(sugarql.COB, time.UnixMilli(report.OccurredAt), *report.LoopCob)
		}
	}
	// item is a record as the page lists it, with the reason the rules suggest for a dose or for carbs
	item := func(kind, id string, at int64, reason *string, options []string) (*sitemodels.ReviewItem, error) {
		item := &sitemodels.ReviewItem{Kind: kind, ID: id, OccurredAt: at, Reason: reason, Reasons: options}
		item.Night = reasons.IsNight(time.UnixMilli(at).In(location))
		if i := nearest(glucoseAt, at); i >= 0 {
			item.Reading = new(units.FromMGDL(glucose[i].Mgdl))
			// Its trend, from the reading about 15 minutes before it, so one reading's noise is not a fall or a rise
			if j := nearest(glucoseAt, glucose[i].OccurredAt-reviewTrend.Milliseconds()); j > i {
				each5 := (glucose[i].Mgdl - glucose[j].Mgdl) * 5 * 60_000 / float64(glucose[i].OccurredAt-glucose[j].OccurredAt)
				item.Falling, item.Rising = each5 <= -reviewFall, each5 >= reviewFall
			}
		}
		if i := nearest(reportAt, at); i >= 0 {
			item.IOB, item.COB = reports[i].LoopIob, reports[i].LoopCob
		}
		if kind != "insulin" && kind != "food" {
			return item, nil
		}
		suggested, err := reasons.Suggest(series, time.UnixMilli(at), float64(low), float64(high))
		if suggested != "" {
			item.Suggested = &suggested
		}
		return item, err
	}
	review := &sitemodels.Review{Items: []*sitemodels.ReviewItem{}, Units: units,
		CanSave: can.IdentityAccessStore(siteContext.IdentityModel, reviewStore, can.ActionUpdate)}
	for _, dose := range doses {
		if byLoop(dose, smbs) {
			continue
		}
		reviewed, err := item("insulin", dose.ID, dose.OccurredAt, dose.Reason, reasons.ForInsulin)
		if err != nil {
			return nil, err
		}
		reviewed.Units = &dose.Dose
		if dose.IsBasalInsulin != nil && *dose.IsBasalInsulin {
			reviewed.Suggested = new(reasons.Basal)
		}
		review.Items = append(review.Items, reviewed)
	}
	for _, intake := range food {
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
	for _, target := range targets {
		reviewed, _ := item("temp_target", target.ID, target.OccurredAt, target.Reason, reasons.ForModes)
		reviewed.LowTarget, reviewed.HighTarget = new(units.FromMGDL(target.LowTargetMgdl)), new(units.FromMGDL(target.HighTargetMgdl))
		reviewed.DurationMinutes, reviewed.Multiplier = &target.DurationMinutes, target.InsulinNeedsScaleFactor
		review.Items = append(review.Items, reviewed)
	}
	switches, err := q.SearchProfileSwitches(ctx, sitedb.SearchProfileSwitchesParams{DateGTE: &since, DateLT: &until, IncludeDeleted: &live, Limit: reviewRows})
	if err != nil {
		return nil, err
	}
	for _, change := range switches {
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
	// The page sends the record's menu by its name, with the other records' menus. An API client sends reason.
	given := sitemodels.ReviewReason{Reason: cmp.Or(r.FormValue(site_data_templ.ReviewPick(&sitemodels.ReviewItem{Kind: kind, ID: id})), r.FormValue("reason"))}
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
	// The reasons chosen for other records and not saved stay chosen
	for _, item := range review.Items {
		if chosen := r.FormValue(site_data_templ.ReviewPick(item)); slices.Contains(item.Reasons, chosen) {
			item.Chosen = chosen
		}
	}
	WriteResponse(w, r, siteContext, http.StatusOK, given, site_data_templ.ReviewTagged(review, given.Reason), false)
}

// interventionChain is how long after an intervention the next is said to follow it, as a low after a correction dose
const interventionChain = 6 * time.Hour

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
	for hour := range int64(24) {
		report.Hours = append(report.Hours, &sitemodels.InterventionHour{Hour: hour})
	}
	// The oldest first, so each knows the one before it
	var before *sitemodels.ReviewItem
	for _, item := range slices.Backward(records.Items) {
		kind, sorted := sortedKind(item)
		if !sorted {
			report.Unsorted++
		}
		if kind != reasons.Low && kind != reasons.High {
			continue
		}
		item.Intervention = new(string(kind))
		if before != nil && item.OccurredAt-before.OccurredAt <= interventionChain.Milliseconds() {
			item.Previous, item.PreviousMinutes = before.Intervention, sitemodels.MsToMinutes(new(item.OccurredAt-before.OccurredAt))
		}
		before = item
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
	return period, report, nil
}
