package sitecollections

import (
	"cmp"
	"errors"
	"net/http"
	"time"

	"github.com/a-h/templ"
	"github.com/go-chi/chi/v5"
	"nighttroop.t1d.nz/models/sitemodels"
	"nighttroop.t1d.nz/server/components/site_templ/site_reports_templ"
	"nighttroop.t1d.nz/server/components/site_templ/site_summary_templ"
	"nighttroop.t1d.nz/server/siteapi/sitecollections/sitedata"

	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/can"
	"nighttroop.t1d.nz/utils/httputils"
)

// The report pages. Each is a page for people, built from the site's summaries, and not a collection.

// PeriodReportHandler is the report page of the day, week, fortnight or month its id names, as week-2026-01-31, or of
// the 7 days to yesterday without one, made from the period, its days and the period before it, to compare with, nil
// when it is out of range; a page for people, so it has no JSON
func PeriodReportHandler(page func(p *sitemodels.SiteSummaryPeriod, days []*sitemodels.SiteSummaryDaily, previous *sitemodels.SiteSummaryPeriod) templ.Component) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		siteContext := SiteContextFor(w, r, (&sitedata.SummaryPeriodsCollection{}).GetName(), can.ActionGet)
		if siteContext == nil {
			return
		}
		if siteContext.AcceptType != httputils.AcceptTypeHTMX && siteContext.AcceptType != httputils.AcceptTypeHTML {
			writeError(w, r, siteContext.AcceptType, apiutils.ErrNotFound)
			return
		}
		now := time.Now()
		id := cmp.Or(chi.URLParam(r, "id"), "week-"+sitedata.LocalDate(now, siteContext.GetSiteTimezone(), -1))
		report, herr := periodReport(r, siteContext, id, now)
		if herr != nil {
			writeError(w, r, siteContext.AcceptType, herr)
			return
		}
		WriteResponse(w, r, siteContext, http.StatusOK, nil, page(report.Period, report.Days, report.Previous), true)
	}
}

// periodReport is the period its id names, its days and the period before it, to compare with, nil when it has no data
func periodReport(r *http.Request, siteContext *httputils.SiteContext, id string, now time.Time) (*site_reports_templ.PeriodReport, *apiutils.HTTPError) {
	row, rows, err := sitedata.SummaryReport(r.Context(), siteContext.SiteDB.Queries(), siteContext, id, now)
	if notFound := (*apiutils.HTTPError)(nil); errors.As(err, &notFound) {
		return nil, notFound
	}
	days, herr := apiutils.Searched(rows, err, "summary_periods", apiutils.WithContext(sitemodels.SummaryDailyFromDB, siteContext))
	if herr != nil {
		return nil, herr
	}
	report := &site_reports_templ.PeriodReport{Period: sitemodels.SummaryPeriodFromDB(row, siteContext), Days: days}
	before := row.Period + "-" + time.UnixMilli(row.StartAt).In(siteContext.GetSiteTimezone()).AddDate(0, 0, -1).Format(time.DateOnly)
	// A period before with no data has nothing to compare with, though some of its numbers, as its time CGM active,
	// are 0 rather than missing
	if previousRow, _, err := sitedata.SummaryReport(r.Context(), siteContext.SiteDB.Queries(), siteContext, before, now); err == nil && previousRow.Days > 0 {
		report.Previous = sitemodels.SummaryPeriodFromDB(previousRow, siteContext)
	}
	return report, nil
}

// PrintReportHandler is the printable report of this month so far and the 3 months before it, each with data its
// overview and AGP on pages of their own, as a month with none would be empty pages; a page for people, so it has no JSON. Each builds four months, so a site has only a few a
// minute.
func PrintReportHandler(w http.ResponseWriter, r *http.Request) {
	siteContext := SiteContextFor(w, r, (&sitedata.SummaryPeriodsCollection{}).GetName(), can.ActionGet)
	if siteContext == nil {
		return
	}
	if siteContext.AcceptType != httputils.AcceptTypeHTML {
		writeError(w, r, siteContext.AcceptType, apiutils.ErrNotFound)
		return
	}
	if allowed, wait := httputils.WithinRateLimitAll(siteContext.Config.RateLimiters.SiteReportPrintLimiter(siteContext.SiteID)); !allowed {
		writeError(w, r, siteContext.AcceptType, apiutils.ErrRateLimitExceeded(wait))
		return
	}
	now := time.Now()
	local := now.In(siteContext.GetSiteTimezone())
	first := time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, local.Location())
	var months []*site_reports_templ.PeriodReport
	for i := range site_reports_templ.PrintMonths {
		report, herr := periodReport(r, siteContext, "month-"+first.AddDate(0, -i, 0).Format(time.DateOnly), now)
		if herr != nil {
			writeError(w, r, siteContext.AcceptType, herr)
			return
		}
		if report.Period.Days > 0 {
			months = append(months, report)
		}
	}
	interventionsPeriod, interventions, herr := interventionsOf(r, siteContext, "")
	if herr != nil {
		writeError(w, r, siteContext.AcceptType, herr)
		return
	}
	WriteResponse(w, r, siteContext, http.StatusOK, nil, site_reports_templ.Printable(now, months, interventionsPeriod, interventions), false)
}

// TDDReportHandler is the TDD report of the month ending on the day its end query names, today so far without one; a
// page for people, so it has no JSON
func TDDReportHandler(w http.ResponseWriter, r *http.Request) {
	siteContext := SiteContextFor(w, r, (&sitedata.SummaryDailyCollection{}).GetName(), can.ActionSearch)
	if siteContext == nil {
		return
	}
	if siteContext.AcceptType != httputils.AcceptTypeHTMX && siteContext.AcceptType != httputils.AcceptTypeHTML {
		writeError(w, r, siteContext.AcceptType, apiutils.ErrNotFound)
		return
	}
	now := time.Now()
	last, ok := site_reports_templ.TDDEnd(r.URL.Query().Get("end"), now, siteContext.GetSiteTimezone())
	if !ok {
		writeError(w, r, siteContext.AcceptType, &apiutils.HTTPError{Status: http.StatusBadRequest, Message: "end is a day of the past year, up to today, as 2026-01-31"})
		return
	}
	first := last.AddDate(0, 0, 1-site_reports_templ.TDDDays)
	rows, err := sitedata.SummaryDaysSoFar(r.Context(), siteContext.SiteDB.Queries(), siteContext, first.Format(time.DateOnly), last.Format(time.DateOnly), now)
	days, herr := apiutils.Searched(rows, err, "summary_daily", apiutils.WithContext(sitemodels.SummaryDailyFromDB, siteContext))
	if herr != nil {
		writeError(w, r, siteContext.AcceptType, herr)
		return
	}
	WriteResponse(w, r, siteContext, http.StatusOK, nil, site_reports_templ.TDDReport(last, days), true)
}

// SummariesReportHandler is the report of the site's summaries, built as it is read, as tables of their numbers, a page for people, so
// it has no JSON
func SummariesReportHandler(w http.ResponseWriter, r *http.Request) {
	siteContext := SiteContextFor(w, r, (&sitedata.SummaryPeriodsCollection{}).GetName(), can.ActionSearch)
	if siteContext == nil {
		return
	}
	if siteContext.AcceptType != httputils.AcceptTypeHTMX && siteContext.AcceptType != httputils.AcceptTypeHTML {
		writeError(w, r, siteContext.AcceptType, apiutils.ErrNotFound)
		return
	}
	first, ok := site_reports_templ.SummariesMonth(r.URL.Query().Get("month"), time.Now(), siteContext.GetSiteTimezone())
	if !ok {
		writeError(w, r, siteContext.AcceptType, &apiutils.HTTPError{Status: http.StatusBadRequest, Message: "month is this month or one of the past year's, as 2026-01"})
		return
	}
	built, err := sitedata.BuiltSummaries(r.Context(), siteContext.SiteDB.Queries(), siteContext, first, time.Now())
	summaries := map[string][]*sitemodels.SiteSummaryPeriod{}
	for _, period := range []string{"day", "week", "fortnight", "month"} {
		models, herr := apiutils.Searched(built[period], err, "summary_periods", apiutils.WithContext(sitemodels.SummaryPeriodFromDB, siteContext))
		if herr != nil {
			writeError(w, r, siteContext.AcceptType, herr)
			return
		}
		summaries[period] = models
	}
	WriteResponse(w, r, siteContext, http.StatusOK, nil, site_reports_templ.SummariesReport(first, summaries), true)
}

// GettingStartedHandler is the guide to setting up the site, a page for people, so it has no JSON
func GettingStartedHandler(w http.ResponseWriter, r *http.Request) {
	siteContext := httputils.GetSiteContext(r.Context())
	if siteContext.AcceptType != httputils.AcceptTypeHTMX && siteContext.AcceptType != httputils.AcceptTypeHTML {
		writeError(w, r, siteContext.AcceptType, apiutils.ErrNotFound)
		return
	}
	WriteResponse(w, r, siteContext, http.StatusOK, nil, site_summary_templ.GettingStartedPage(), true)
}
