package reasons

import "github.com/grahamjenson/nighttroop/modules/sugarql"

// ChainRules are what the Interventions report asks at an intervention: whether another, against what the rule
// names last, was 6 hours or less before it, as carbs against a low after a dose against a high. Two against the same
// are a sum of 2, as the intervention is itself in its 6 hours.
var ChainRules = sugarql.MustRules(
	"low_after_high", `intervention{against="low"} and intervention{against="high"} in last 6h`,
	"high_after_low", `intervention{against="high"} and intervention{against="low"} in last 6h`,
	"low_after_low", `intervention{against="low"} and sum(intervention{against="low"}[6h]) >= 2`,
	"high_after_high", `intervention{against="high"} and sum(intervention{against="high"}[6h]) >= 2`,
)
