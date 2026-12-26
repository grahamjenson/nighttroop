package controlmodels

import (
	"time"

	"github.com/grahamjenson/nighttroop/modules/sugarql"
)

// SugarQLPage is a rule asked of a site's data, with how each part of it was answered: the page a control admin asks
// SugarQL rules of a site on, to see how a rule works and why an alarm did or did not start
type SugarQLPage struct {
	SiteID string `json:"site_id"`
	// Rule is the rule as it was written, At the time it is asked at, in the site's timezone, and Hours how long
	// before it the series it is asked of is
	Rule  string    `json:"rule"`
	At    time.Time `json:"at"`
	Hours int       `json:"hours"`
	// AtNow is whether the rule is asked at the time now, as no time was given
	AtNow bool `json:"at_now"`
	// Vars are the rule's variables, each with the value it was asked with
	Vars []SugarQLVar `json:"vars"`
	// Issues are what is wrong with the rule or its values, when it could not be asked
	Issues []SugarQLIssue `json:"issues"`
	// Result is how the rule was answered, when it was asked
	Result *SugarQLResult `json:"result,omitempty"`
	// Examples are rules to try, and Alarms each of the site's alarms as a rule with the site's settings as its values
	Examples []SugarQLExample `json:"examples"`
	Alarms   []SugarQLExample `json:"alarms"`
}

// SugarQLVar is a variable of a rule: its name, its type with the unit and range of its values, and its value as text
type SugarQLVar struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	Unit  string `json:"unit"`
	Value string `json:"value"`
}

// SugarQLIssue is something wrong with a rule: what, and the character of the rule it is at, with the text there
type SugarQLIssue struct {
	Message string `json:"message"`
	At      int    `json:"at"`
	Text    string `json:"text"`
}

// SugarQLExample is a rule to ask, with a name and the values of its variables
type SugarQLExample struct {
	Name string            `json:"name"`
	Note string            `json:"note"`
	Rule string            `json:"rule"`
	Vars map[string]string `json:"vars"`
}

// SugarQLResult is a rule's answer and how it was found
type SugarQLResult struct {
	// From and To are the time of the series the rule was asked of
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
	// Part is the rule and each part in it: its answer, when it was asked, the time it looked at and the values it
	// read
	Part *sugarql.Part `json:"part"`
	// Periods are the times of the series the rule was true for
	Periods []sugarql.Period `json:"periods"`
	// Metrics are the metrics the rule reads, each with its values in the series
	Metrics []SugarQLMetric `json:"metrics"`
	// Loaded are the metrics that were read from the site's database to answer
	Loaded []string `json:"loaded"`
}

// SugarQLMetric is a metric a rule reads: whether it is an event or a state, and its values in the series
type SugarQLMetric struct {
	Name   string          `json:"name"`
	State  bool            `json:"state"`
	Points []sugarql.Value `json:"points"`
}
