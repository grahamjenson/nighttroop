package controlcollections

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/models/controlmodels"
	"nighttroop.t1d.nz/server/components/control_templ/control_sites_templ"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/settings"
	"nighttroop.t1d.nz/utils/siteseries"
	"nighttroop.t1d.nz/utils/sugarql"
)

// The hours of data a rule is asked of on the SugarQL page: what it is with none given, and the most
const sugarQLHours, sugarQLMaxHours = 4, 72

// sugarQLAtLayout is how the page's time field writes a time, in the site's timezone
const sugarQLAtLayout = "2006-01-02T15:04"

// sugarQLExamples are the rules the page offers to try, one of each thing a rule can do. Their names are in the
// page's template.
var sugarQLExamples = []string{
	"glucose < 72",
	"glucose_reading in last 20m",
	"no glucose_reading for 20m",
	"glucose > 180 for 30m",
	"delta(glucose[15m]) <= -15",
	"delta(glucose[15m]) >= 15 at last glucose_reading",
	"glucose > 180 and delta(glucose[15m]) > 0",
	"glucose < 72 or glucose > 180",
	"glucose_reading < 72 then glucose_reading >= 72 within 1h",
	"hour < 6 and glucose < 80",
	"device_status in last 30m",
}

// SugarQLHandler asks a SugarQL rule of a site's data and shows how each part of it was answered: the rule, the time
// to ask it at, the hours of data before it and the values of its variables are in the query. Only admins can, as it
// reads the site's data.
func (s *SitesCollection) SugarQLHandler(w http.ResponseWriter, r *http.Request) {
	controlContext, acceptType := httputils.GetControlContext(r.Context()), httputils.GetAcceptType(r)
	siteDB, site, err := controlContext.ControlDB.GetSite(r.Context(), chi.URLParam(r, "id"))
	switch {
	case errors.Is(err, db.ErrSiteNotFound):
		WriteError(w, r, acceptType, apiutils.ErrNotFound)
		return
	case err != nil || siteDB == nil:
		slog.ErrorContext(r.Context(), "Cannot open a site to ask a rule of it", "site_id", chi.URLParam(r, "id"), "error", err)
		WriteError(w, r, acceptType, apiutils.ErrInternalServerError)
		return
	}
	page := SugarQLPage(r.Context(), siteDB.Queries(), site, r.URL.Query(), time.Now())
	WriteResponse(w, r, acceptType, http.StatusOK, page, control_sites_templ.SugarQL(page))
}

// SugarQLPage is a rule asked of a site's data at now, or at the time the query gives: the query has rule, at (a
// time in the site's timezone), hours and var.<name> for each variable. With no rule it is the first example.
func SugarQLPage(ctx context.Context, q *sitedb.Queries, site *controldb.Site, query url.Values, now time.Time) *controlmodels.SugarQLPage {
	own := settings.NewContextSettings(site, nil)
	location := own.Location()
	page := &controlmodels.SugarQLPage{SiteID: site.ID, Rule: strings.TrimSpace(query.Get("rule")), At: now.In(location), AtNow: true, Hours: sugarQLHours}
	if page.Rule == "" {
		page.Rule = sugarQLExamples[0]
	}
	if at, err := time.ParseInLocation(sugarQLAtLayout, query.Get("at"), location); err == nil {
		page.At, page.AtNow = at, false
	}
	if hours, err := strconv.Atoi(query.Get("hours")); err == nil {
		page.Hours = min(max(hours, 1), sugarQLMaxHours)
	}

	// The site's alarms, each with the site's settings, are rules to try, and their values are what a variable of
	// their names is with none given
	values := own.Values()
	on := &values.Alarms
	on.UrgentLow.Enabled, on.Low.Enabled, on.LowPrediction.Enabled, on.UrgentHigh.Enabled, on.High.Enabled = true, true, true, true, true
	on.FastRise.Enabled, on.FastDrop.Enabled, on.NoData.Enabled, on.DeviceBatteryLow.Enabled = true, true, true, true
	defaults := map[string]string{}
	for _, alarm := range alarms.FromSettings(values) {
		example := controlmodels.SugarQLExample{Name: string(alarm.Type()), Rule: alarm.Rule().String(), Vars: map[string]string{}}
		for name, value := range alarm.Vars() {
			example.Vars[name] = fmt.Sprint(value)
			defaults[name] = fmt.Sprint(value)
		}
		page.Alarms = append(page.Alarms, example)
	}
	for _, rule := range sugarQLExamples {
		page.Examples = append(page.Examples, controlmodels.SugarQLExample{Name: rule, Rule: rule})
	}

	rule, issues := sugarql.Validate(page.Rule, sugarql.Check{Metrics: sugarql.Catalog})
	for _, issue := range issues {
		page.Issues = append(page.Issues, controlmodels.SugarQLIssue{Message: issue.Message, At: issue.At, Text: issue.Text})
	}
	if rule == nil {
		return page
	}
	// Each variable has the value the query gives it, or else the site's setting of its name
	vars, types := sugarql.Vars{}, sugarql.VariableTypes(rule, sugarql.Catalog)
	for _, name := range sugarql.Variables(rule) {
		variable := controlmodels.SugarQLVar{Name: name, Type: types[name].Name, Unit: types[name].Unit, Value: defaults[name]}
		if query.Has("var." + name) {
			variable.Value = strings.TrimSpace(query.Get("var." + name))
		}
		page.Vars = append(page.Vars, variable)
		if number, err := strconv.ParseFloat(variable.Value, 64); types[name].Name == sugarql.Text.Name {
			vars[name] = variable.Value
		} else if err == nil {
			vars[name] = number
		} else if variable.Value != "" {
			vars[name] = variable.Value
		}
	}

	if page.At.After(now) {
		page.At = now.In(location)
	}
	series := siteseries.Before(ctx, q, time.Duration(page.Hours)*time.Hour, page.At, now, location)
	part, err := series.Explain(rule, page.At, vars)
	if err != nil {
		page.Issues = append(page.Issues, controlmodels.SugarQLIssue{Message: err.Error()})
		return page
	}
	periods, err := series.Periods(rule, vars)
	if err != nil {
		page.Issues = append(page.Issues, controlmodels.SugarQLIssue{Message: err.Error()})
		return page
	}
	page.Result = &controlmodels.SugarQLResult{From: series.From(), To: series.To(), Part: part, Periods: periods, Loaded: series.Loaded()}
	// The metrics the rule reads, a state that is of an event as the event it is of
	names := map[string]bool{}
	for _, name := range sugarql.Metrics(rule) {
		if of := sugarql.Catalog[name].Of; of != "" {
			name = of
		}
		names[name] = true
	}
	for _, name := range slices.Sorted(maps.Keys(names)) {
		page.Result.Metrics = append(page.Result.Metrics, controlmodels.SugarQLMetric{Name: name, State: sugarql.Catalog[name].Kind == sugarql.State, Points: series.Points(name)})
	}
	return page
}
