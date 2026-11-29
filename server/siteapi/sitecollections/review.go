package sitecollections

import (
	"encoding/json"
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
	"nighttroop.t1d.nz/server/siteapi/sitecollections/sitedata"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/can"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/i18n"
	"nighttroop.t1d.nz/utils/reasons"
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

// reviewOf is the site's doses and carbs of the last reviewDays that a person gave and that have no reserved reason,
// the newest first, each with its glucose, IOB and COB then and the reason suggested for it
func reviewOf(r *http.Request, siteContext *httputils.SiteContext) (*sitemodels.Review, error) {
	q, ctx := siteContext.SiteDB.Queries(), r.Context()
	since, live := time.Now().AddDate(0, 0, -reviewDays).UnixMilli(), false
	doses, err := q.SearchInsulinDoses(ctx, sitedb.SearchInsulinDosesParams{DateGTE: &since, IncludeDeleted: &live, Limit: reviewRows})
	if err != nil {
		return nil, err
	}
	food, err := q.SearchFoodIntakes(ctx, sitedb.SearchFoodIntakesParams{DateGTE: &since, IncludeDeleted: &live, Limit: reviewRows})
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
	// What was known then: the glucose and the loop's reports of the same days, the newest first
	glucose, err := q.SearchGlucoseReadings(ctx, sitedb.SearchGlucoseReadingsParams{DateGTE: &since, Limit: reviewRows})
	if err != nil {
		return nil, err
	}
	reports, err := q.DeviceReportsLoopBetween(ctx, sitedb.DeviceReportsLoopBetweenParams{Start: since, End: time.Now().UnixMilli(), Limit: reviewRows})
	if err != nil {
		return nil, err
	}
	glucoseAt, reportAt, doseAt, foodAt := make([]int64, len(glucose)), make([]int64, len(reports)), []int64{}, []int64{}
	for i, reading := range glucose {
		glucoseAt[i] = reading.OccurredAt
	}
	for i, report := range reports {
		reportAt[i] = report.OccurredAt
	}
	// Only what a person gave pairs: a loop's own doses are not a meal's
	for _, dose := range doses {
		if !byLoop(dose, smbs) {
			doseAt = append(doseAt, dose.OccurredAt)
		}
	}
	for _, intake := range food {
		if intake.Carbs != nil && *intake.Carbs > 0 {
			foodAt = append(foodAt, intake.OccurredAt)
		}
	}
	low, high := siteContext.GetSiteRangeMgdl()
	units := sitemodels.ContextUnits(siteContext)
	item := func(kind, id string, at int64, reason *string, others []int64, options []string) (*sitemodels.ReviewItem, reasons.Record) {
		item := &sitemodels.ReviewItem{Kind: kind, ID: id, OccurredAt: at, Reason: reason, Reasons: options}
		record := reasons.Record{At: time.UnixMilli(at), LowMgdl: float64(low), HighMgdl: float64(high)}
		if i := nearest(glucoseAt, at); i >= 0 {
			record.Mgdl = &glucose[i].Mgdl
			item.Reading = new(units.FromMGDL(glucose[i].Mgdl))
			// Falling by the reading before it, if that is near it too
			if i+1 < len(glucose) && glucose[i].OccurredAt-glucose[i+1].OccurredAt <= reviewNear.Milliseconds() {
				minutes := float64(glucose[i].OccurredAt-glucose[i+1].OccurredAt) / 60_000
				record.Falling = minutes > 0 && (glucose[i+1].Mgdl-glucose[i].Mgdl)*5/minutes >= reviewFall
				item.Falling = record.Falling
			}
		}
		if i := nearest(reportAt, at); i >= 0 {
			item.IOB, item.COB = reports[i].LoopIob, reports[i].LoopCob
		}
		// The nearest of the other, however far, within the days read
		for _, other := range others {
			if gap := time.Duration(abs(other-at)) * time.Millisecond; record.PairedWithin == nil || gap < *record.PairedWithin {
				record.PairedWithin = &gap
			}
		}
		return item, record
	}
	review := &sitemodels.Review{Items: []*sitemodels.ReviewItem{}, Units: units,
		CanSave: can.IdentityAccessStore(siteContext.IdentityModel, reviewStore, can.ActionUpdate)}
	for _, dose := range doses {
		if byLoop(dose, smbs) || reasons.KindOf(dose.Reason) != reasons.Unknown {
			continue
		}
		reviewed, record := item("insulin", dose.ID, dose.OccurredAt, dose.Reason, foodAt, reasons.ForInsulin)
		reviewed.Units, record.Units = &dose.Dose, dose.Dose
		suggested := reasons.Suggest(record)
		if dose.IsBasalInsulin != nil && *dose.IsBasalInsulin {
			suggested = reasons.Basal
		}
		if suggested != "" {
			reviewed.Suggested = &suggested
		}
		review.Items = append(review.Items, reviewed)
	}
	for _, intake := range food {
		if intake.Carbs == nil || *intake.Carbs <= 0 || reasons.KindOf(intake.Reason) != reasons.Unknown {
			continue
		}
		reviewed, record := item("food", intake.ID, intake.OccurredAt, intake.Reason, doseAt, reasons.ForCarbs)
		reviewed.Carbs, reviewed.Name, record.Carbs = intake.Carbs, intake.Name, *intake.Carbs
		if suggested := reasons.Suggest(record); suggested != "" {
			reviewed.Suggested = &suggested
		}
		review.Items = append(review.Items, reviewed)
	}
	slices.SortStableFunc(review.Items, func(a, b *sitemodels.ReviewItem) int { return int(min(max(b.OccurredAt-a.OccurredAt, -1), 1)) })
	review.Items = review.Items[:min(len(review.Items), reviewItems)]
	return review, nil
}

// reviewStore is the store whose permissions the Review page has: to search it to read the page, to update it to save
var reviewStore = (&sitedata.InsulinDosesCollection{}).GetName()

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
	kind, id, given := chi.URLParam(r, "kind"), chi.URLParam(r, "id"), sitemodels.ReviewReason{Reason: r.FormValue("reason")}
	if given.Reason == "" {
		_ = json.NewDecoder(r.Body).Decode(&given)
	}
	allowed := map[string][]string{"insulin": reasons.ForInsulin, "food": reasons.ForCarbs}[kind]
	if allowed == nil {
		writeError(w, r, siteContext.AcceptType, apiutils.ErrNotFound)
		return
	}
	if !slices.Contains(allowed, given.Reason) {
		writeError(w, r, siteContext.AcceptType, apiutils.ErrConstraintCheckFailedWithHint(i18n.NewError("errors.data.review_reason")))
		return
	}
	q := siteContext.SiteDB.Queries()
	var err error
	if kind == "insulin" {
		_, err = q.UpdateInsulinDose(r.Context(), sitemodels.InsulinDoseToUpdate(&sitemodels.SiteInsulinDose{ID: id, Reason: &given.Reason}, siteContext))
	} else {
		_, err = q.UpdateFoodIntake(r.Context(), sitemodels.FoodIntakeToUpdate(&sitemodels.SiteFoodIntake{ID: id, Reason: &given.Reason}, siteContext))
	}
	if herr := apiutils.ErrorFor(err, "review"); herr != nil {
		writeError(w, r, siteContext.AcceptType, herr)
		return
	}
	WriteResponse(w, r, siteContext, http.StatusOK, given, site_data_templ.ReviewTagged(given.Reason), false)
}
