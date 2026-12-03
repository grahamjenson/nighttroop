# SugarQL

SugarQL is the query language for the data of a site. A rule is a SugarQL query: a string that is true, false or
unknown at one time. The code is in `utils/sugarql`. The engine keeps no state and does no I/O.

| Used by | Code | Rules |
|---|---|---|
| Alarms | `utils/alarms` | [Alarms](#alarms) |
| Reasons that the Review page suggests | `utils/reasons` | [Suggested reasons](#suggested-reasons) |
| Interventions report | `ChainRules` in `utils/sugarql/catalog.go` | [Interventions report](#interventions-report) |

```mermaid
flowchart TD
    ruleText["Rule string"] -->|"Parse"| query["Query structs"]
    query --> ask["Ask at one time"]
    series["Series: values of the site"] --> ask
    ask --> has{"Metric has a value?"}
    has -->|"yes"| compare["Compare: true or false"]
    has -->|"no, an event"| isFalse["False"]
    has -->|"no, a state"| unknown["Unknown"]
    compare --> join["Join with and, or, not"]
    isFalse --> join
    unknown --> join
    join --> answer["Answer: true, false or unknown"]
    answer --> onlyTrue["Only true starts an alarm"]
```

## Metrics: events and states

A `Series` holds the values of a site from one time to another: 31 days at most. Each value is of a metric, at a
time to the millisecond. A `Schema` says if a metric is an event or a state. `Catalog` is the schema of the metrics
below.

| | Event | State |
|---|---|---|
| What it is | A thing that occurs at one time: a dose, carbs, a reading | A value that is true at each time: glucose, IOB, a battery |
| How long it lasts | One instant | Until the next value, but not longer than its hold |
| `metric`, `metric < 5` | It occurred at this time (with this value) | It has a value now (and the value is this) |
| No value | False | Unknown. See [Answers](#answers-true-false-or-unknown). |
| Use it with | A window: `insulin in last 30m`, `then` | A comparison: `glucose < 70` |
| The caller | `Add(metric, at, value)`. Events at the same millisecond are added. | `Set(metric, at, value)`. For one time, the value written last is used. |

### Events

| Metric | Value | Type |
|---|---|---|
| `glucose_reading` | The reading, in mg/dL | `glucose` |
| `carbs` | Grams eaten | `grams` |
| `insulin` | Units that a person gave. Not the doses of a loop. | `units` |
| `temp_basal` | The rate of a temp basal that was set, in U/hr | `rate` |
| `site_change` | 1 for a site change or a cannula fill | `number` |
| `device_status` | 1 when a device reports | `number` |
| `intervention` | 1, with the label `against`: `low` or `high` | `number` |

### States

| Metric | Value | Type | Hold |
|---|---|---|---|
| `glucose` | The newest `glucose_reading`, in mg/dL | `glucose` | 12 minutes |
| `iob` | The insulin on board that a loop reports, in units | `units` | 15 minutes |
| `cob` | The carbs on board that a loop reports, in grams | `grams` | 15 minutes |
| `basal` | The rate of insulin, in U/hr. During a temp basal, the rate of the temp basal. | `rate` | Until the next value (24 hours at most) |
| `battery` | The battery of a device, in percent | `percent` | 1 hour |
| `charging` | 1 if a device charges, 0 if not | `number` | 1 hour |

- The **hold** is the time that a value stays the value of the state. After the hold, the state has no value.
- `glucose` comes from `glucose_reading`. The caller adds the readings only.
- The caller can write values in any order.
- `hour` is a metric that each time has: the hour of the day, 0 to 23, in the timezone of the series.
- To ask how old the newest event is, use `no ... for`. There is no `age()` function. If the rule must be false
  when there is no event at all, add `count(site_change[14d]) > 0 and`.
- A thing with a duration is an event for its start and a state for its effect: `temp_basal` and `basal`.

### Load only the data that a rule reads

- **Loaders.** `s.Load(metric, func(s *sugarql.Series) error)` gives the series a function for a metric. The series
  calls it one time, when a rule first reads the metric. Use one query, from `s.From()` to `s.To()`.
- **Rules stop early.** `carbs and insulin in last 30m` does not read insulin at a time that has no carbs. Put
  the cheap or rare metric first.
- `Metrics(rule)` gives the metrics that a rule reads. `Reach(rule, vars)` gives the time that it reads before
  and after the time it is asked at.
- `s.Loaded()` gives the metrics that were loaded.
- If a loader returns an error, the rule that read its metric returns the error. So does each rule asked after it.
- `utils/siteseries` has the loaders that read the database of a site (`siteseries.Last`, `siteseries.Before`).
  - It loads `glucose_reading`, `device_status`, `battery`, `charging`, `insulin`, `carbs`, `site_change`, `iob`
    and `cob`.
  - It has no loader for `basal`, `temp_basal` and `intervention`. The Interventions report adds `intervention`
    itself.
  - A reading or a device status with a time after now, from a clock that is ahead, is at the time now.

| Cost, on a development computer | Time |
|---|---|
| A series of 31 days with a reading each 5 minutes | 9,000 values, about 140 KB |
| A check of the 8 glucose alarms, after the readings are loaded | About 16 microseconds |
| A check of `no site_change for 10d`, or of a basal rate (binary search) | About 1 microsecond |
| A replay of 2 rules over 31 days | About 80 milliseconds |

## The language

| Rule | It is true if |
|---|---|
| `carbs` | Carbs were eaten at this time. |
| `glucose < 70` | Glucose is less than 70. The operators are `<`, `<=`, `>`, `>=`, `=` and `!=`. |
| `insulin in last 30m` | Insulin was given in the last 30 minutes. |
| `carbs in next 30m` | Carbs are eaten in the next 30 minutes. |
| `insulin within 15m` | Insulin was given 15 minutes or less before or after. |
| `glucose > 180 for 30m` | Glucose is more than 180 for all of the last 30 minutes. |
| `no glucose_reading for 20m` | The newest reading is 20 minutes old or older, or there is none. |
| `no glucose_reading >= 70 for 15m` | No reading of the last 15 minutes was 70 or more. |
| `no glucose` | Glucose has no value. |
| `insulin then carbs within 20m then glucose < 70 within 2h` | A [sequence](#sequences): insulin at this time, carbs in the next 20 minutes, then glucose less than 70 in the 2 hours after the carbs. |
| `insulin then carbs within 2h until glucose < 70` | The sequence, if glucose is not less than 70 between the insulin and the carbs. |
| `last(glucose offset 15m) < 70` | The newest reading that is 15 minutes old or older is less than 70. |
| `sum(carbs[2h]) > 60` | The carbs of the last 2 hours are more than 60. `min`, `max` and `avg` have the same form. |
| `count(glucose_reading[10m] offset 5m) > 0` | A reading came from 15 minutes before to 5 minutes before. |
| `delta(glucose[15m]) <= -15` | Glucose fell 15 or more in the last 15 minutes: the newest value less the oldest. |
| `predict_linear(glucose[15m], 30m) < 70` | On the line through the last 15 minutes, glucose is less than 70 in 30 minutes. |
| `extrapolate(glucose[15m], 30m) < 70` | The same, on the line from the oldest reading of the last 15 minutes to the newest. |
| `absent(glucose_reading[20m])` | The same as `no glucose_reading for 20m`. |
| `glucose < 70 for 15m at last glucose_reading` | The rule before `at last` was true at the time of the newest reading. With no reading, false. |
| `battery{device="phone"} < 20` | The battery of the phone is less than 20. See [labels](#metrics-with-labels). |
| `hour < 6` | The time is from 00:00 to 05:59. |
| `a and (b or c)`, `not a` | `and` joins before `or`. Brackets group. |

- A time is `20m`, `2h` or `1d`. A window and a range include the two times at their ends: `carbs in last 30m` is
  true for carbs exactly 30 minutes before.
- Without a range, a function uses all the values before: `count(glucose_reading) > 0`.
- `offset` moves a range back: `[10m] offset 5m` is the 10 minutes that ended 5 minutes before.
- Two events are almost never at the same millisecond. To ask for two events together, say how near they are:
  `carbs and insulin within 1m`.
- Use `at last` for a rule that is measured by readings and not by the clock.
- Limits: a rule has 1000 characters at most, brackets 20 deep at most, and a sequence of 8 steps at most.

### Variables and types

- A variable starts with `$`: `glucose < $low`. The caller gives its value: `sugarql.Vars{"low": 70}`.
- A variable with no value is an error: `no value for $low`. The engine has no defaults.
- A variable gets the type of the metric that it is compared with. A rule can state the type: `$many::count`.
- A variable for a time is in `minutes`: `glucose < $low for $low_minutes`, `[$range]`, `within $wait`.
- A variable can be the value of a label: `battery{device=$device}`. Its type is `text`.
- The engine has each value in the unit of its type. A `glucose` is always mg/dL.
- `Variables(rule)` gives the names. `VariableTypes(rule, schema)` gives the types, so that a form can show a
  `glucose` in mmol/L and convert it to mg/dL.

| Type | Unit | Values | Used for |
|---|---|---|---|
| `glucose` | mg/dL | 20 to 1000 | `glucose`, `glucose_reading`, `predict_linear(glucose...)` |
| `glucose_change` | mg/dL | 0 to 500, with `-` in the rule | `delta(glucose[15m])` |
| `minutes` | min | 0 to 44640, whole | Each time |
| `units` | U | 0 to 500 | `insulin`, `iob` |
| `rate` | U/hr | 0 to 50 | `basal`, `temp_basal` |
| `grams` | g | 0 to 1000 | `carbs`, `cob` |
| `percent` | % | 0 to 100 | `battery` |
| `hour` | h | 0 to 23, whole | `hour` |
| `count` | | 0 to 44640, whole | `count` |
| `number` | | -1e9 to 1e9 | A metric with no type |
| `text` | | Text | The value of a label |


A value that is not in its type is an error:

- When a rule is asked: `$low of 0 is outside glucose: 20 to 1000 mg/dL`.
- When `Validate` checks a rule: `glucose < 3.9` and `glucose < -70` are `out_of_range`. Thus a number in mmol/L
  is found.

### Answers: true, false or unknown

- A **state** with no value is **unknown**: `glucose < 70` with no reading in the last 12 minutes.
- An **event** with no value did not occur: `carbs > 20` with no carbs is false.
- `glucose > 180 for 30m` is unknown if the series does not have the full 30 minutes.
- `and`, `or` and `not` keep unknown where the answer depends on it (Kleene logic):

  | `a` | `b` | `a and b` | `a or b` | `not a` |
  |---|---|---|---|---|
  | true | unknown | unknown | true | false |
  | false | unknown | false | unknown | true |
  | unknown | unknown | unknown | unknown | unknown |

- A rule that asks if a metric is there is never unknown. Use it to say what a rule does without a value:
  `no glucose_reading for 15m or glucose >= $low`.
- `At`, `Now`, `Where` and `Rules.First` use only a true answer. An alarm does not start on an unknown answer.

### Sequences

```
insulin then carbs within 20m then glucose < 70 within 2h until glucose > 180
```

- Each step after the first has the time it can be after the step before it.
- A sequence is true at the time of its first step.
- A step can be at the same time as the step before it.
- If the `until` rule is true at a time between the first step and the last step, the sequence is not true.
- A step is one term. Use brackets for a step with `and` or `or`: `(carbs and glucose < 70) then insulin within 1h`.
- `s.Matches(rule, vars)` gives the time of each step: `match.Steps[0]`, `match.Steps[1]`.

### Metrics with labels

Use labels when one name is for many things: `s.Set("battery", at, 15, "device", "phone")`.

- `battery{device="phone"} < 20` asks about the phone only.
- `battery < 20` is true if it is true for one or more devices.
- To ask a rule that joins metrics of the same device, ask it for each device:
  `s.With("device", device).Now(rule, vars)`, for each of `s.Values("device")`.

### Check a rule that a person wrote

- `Parse` gives one error, a `*SyntaxError` with the position: `"und" is not expected (at character 14)`.
- `Validate` gives each problem as an `Issue`, in the order of the string. `Code` is for a message in the language
  of the person. `At` and `Text` are for a mark in the text field.

```go
query, issues := sugarql.Validate("glucos < $lo and carb > 20 for 2d",
	sugarql.Check{Metrics: sugarql.Catalog, Vars: []string{"low", "high"}, MaxSpan: 24 * time.Hour})
```

| Code | At | Text | Message |
|---|---|---|---|
| `unknown_metric` | 0 | `glucos` | "glucos" is not a metric: use basal, battery, carbs, ... |
| `unknown_variable` | 9 | `$lo` | $lo is not a variable: use $high, $low |
| `unknown_metric` | 17 | `carb` | "carb" is not a metric: use ... |
| `span_too_long` | 31 | `2d` | 48h is too long: a rule looks at most 24h |

| Other code | Cause |
|---|---|
| `syntax`, `unknown_function` | The string is not a rule. |
| `unknown_type` | A stated type that the engine does not have. |
| `type_conflict` | A variable that is compared as two types: `glucose < $x and carbs > $x`. |
| `out_of_range` | A number in the rule, or a value in `Check.Values`, that is not in its type. |
| `never_known` | `delta`, `predict_linear` or `extrapolate` of a range of less than 1 minute, which holds 1 value. |
| `no_range` | With a `MaxSpan`, a function with no range: `count(glucose_reading) > 0` reads the full series. |
| `too_costly` | The rule looks at more than `MaxCost` minutes of data for one check. `Cost(rule, vars, longest)` gives the number. A window in a window multiplies: `(glucose > 180 for 24h) for 24h` looks at 2 million minutes. |

### Ask a rule

```go
rule, err := sugarql.Parse("no glucose_reading for 20m") // each struct has a String() that gives the string back
s := sugarql.New(from, now, location)
s.Add("glucose_reading", readingTime, 104)
```

| Call | Gives |
|---|---|
| `s.Ask(rule, at, vars)` | True, false or unknown, and the metrics that have no value: `{Truth: Unknown, Missing: ["glucose"]}` |
| `s.Now(rule, vars)` | The answer at the end of the series: an alarm |
| `s.At(rule, recordTime, vars)` | The answer at a time: a record |
| `s.Where(rule, vars)` | Each time where the rule starts to be true: a report |
| `s.Matches(rule, vars)` | The same, with the time of each step of a sequence |
| `s.Periods(rule, vars)` | Each time that the rule was true, from its start to its end: when an alarm was active |
| `rules.First(s, at, vars)` | The name of the first rule that is true |
| `s.Explain(rule, at, vars)` | For each part of the rule: its answer, the metrics with no value, the time it was asked at, the time it looked at, and the values it read |
| `s.Compare(before, beforeVars, after, afterVars)` | A replay: each time where the answer is different after a change of the rule or of its variables |
| `rules.Compare(s, times, beforeVars, after, afterVars)` | A replay: each record whose first true rule has a different name after a change |

- Each call also returns an error: a variable has no value, or a loader failed.
- A period has exact times. Its end is the first time that the answer is different. `carbs` is true for
  1 millisecond.
- A replay asks exactly what a check asks. It asks the rule only at the times where its answer can change.
- A control admin sees `Explain` at `/sites/<site>/sugarql` on the control site. Use it to find why an alarm did
  or did not start.

## The catalog

### Alarms

Each alarm has its rule on its own struct in `utils/alarms` (`Rule()`, `Vars()`).

| Alarm | Rule |
|---|---|
| `urgent_low` | `last(glucose) < $urgent_low` |
| `low` | `glucose < $low and no glucose_reading >= $low for $low_minutes` |
| `predicted_low` | `(delta(glucose[15m]) < 0 and count(glucose_reading[10m] offset 5m) > 0 and extrapolate(glucose[15m], $predict_minutes) < $low) at last glucose_reading` |
| `urgent_high` | `last(glucose) > $urgent_high` |
| `high` | `glucose > $high and no glucose_reading <= $high for $high_minutes` |
| `fast_rise` | `delta(glucose[$rise_minutes]) >= $rise at last glucose_reading` |
| `fast_drop` | `delta(glucose[$drop_minutes]) <= -$drop at last glucose_reading` |
| `no_data` | `count(glucose_reading) > 0 and no glucose_reading for $no_data_minutes` |
| `device_battery` | `(last(battery{device=$device}) < $percent and not last(charging{device=$device}) = 1) or (count(device_status{device=$device}) > 0 and no device_status{device=$device} for $battery_minutes)` |

- A check asks each rule of one series of the last 4 hours, at the time now:
  `alarms.IsActive(alarm, series, now)`.
- The history of an alarm: `series.Periods(alarm.Rule(), alarm.Vars())`.
- The repeat time, the louder alarm that makes an alarm quiet, and the snooze are not in the rule. They are the
  state of an alarm, in `utils/alarms`.

How the rules behave:

- `low` and `high`:
  - `glucose < $low`: glucose is under the low now.
  - `no glucose_reading >= $low for $low_minutes`: no reading of the minutes was at or over the low. Thus one
    reading can start the alarm.
  - The alarm stops 12 minutes after the newest reading, because glucose is then unknown. The `no_data` alarm is
    for that time.
- `predicted_low`, `fast_rise` and `fast_drop`:
  - `at last glucose_reading`: the range is from the newest reading, not from the time now.
  - The alarm stops when the newest reading is about 4 hours old.
- `urgent_low`, `urgent_high` and `no_data` stay active when no reading comes.
- `device_battery`:
  - It uses the newest battery that a status had.
  - It is for one device, which a person sets. With none set, it is for the first of the list.
  - The alarm stops when the newest status is more than 28 hours old.
- If a setting has a value that its rule cannot have, the check returns an error.

### Suggested reasons

`reasons.SignalsOf` gives the signals of a site. A signal is a rule with a reason and a weight.

1. The Review page asks each signal at the time of the record, of the site's series (`utils/siteseries`).
2. It adds the weights of the true signals for each reason.
3. It suggests the reason with the most weight, if the weight is 2 or more and no other reason has the same.

The rules use these parts:

| Part | Rule |
|---|---|
| Few carbs alone | `carbs <= 20 and no insulin within 30m` |
| More carbs alone | `carbs > 20 and no insulin within 30m` |
| A dose alone | `insulin and no carbs within 30m` |
| Night | `hour < 6` |
| In range | `glucose >= $low and glucose <= $high` |

`$low` and `$high` are the range of the site. `$near_low` is `$low` plus 20 mg/dL.

| Reason | Weight | Rule |
|---|---|---|
| `meal` | 4 | `insulin then carbs within 30m` |
| `meal` | 4 | `carbs then insulin within 15m` |
| `meal` | 4 | `carbs and insulin in last 30m` |
| `meal` | 4 | `insulin and carbs in last 15m` |
| `prime` | 6 | `insulin <= 2 and site_change in last 15m` |
| `low` | 2 | few carbs alone `and glucose < $low` |
| `prevent-low` | 2 | few carbs alone `and` in range `and (glucose < $near_low or delta(glucose[15m]) <= -15)` |
| `high` | 2 | few carbs alone `and glucose > $high` |
| `meal` | 2 | more carbs alone `and (no glucose or glucose >= $low)` |
| `high` | 2 | a dose alone `and glucose > $high` |
| `meal` | 2 | a dose alone `and cob >= 10` |
| `prevent-high` | 2 | a dose alone `and` in range `and delta(glucose[15m]) >= 15` |
| `low` | 2 | night `and` few carbs alone `and no glucose` |
| `prevent-low` | 2 | night `and` few carbs alone `and` in range |
| `high` | 2 | night `and` a dose alone `and no glucose` |
| `prevent-high` | 2 | night `and` a dose alone `and` in range |

Each alarm below is also a signal, with the settings of the alarm. The alarm does not have to be on. The rule is
`<record> and (<rule of the alarm>) in last <window>`.

| Alarm | Record | Window | Also | Reason | Weight |
|---|---|---|---|---|---|
| `urgent_low` | `carbs` | `20m` | | `low` | 1 |
| `low` | `carbs` | `20m` | | `low` | 2 |
| `predicted_low` | `carbs` | `20m` | `and` in range | `prevent-low` | 2 |
| `fast_drop` | `carbs` | `20m` | `and` in range | `prevent-low` | 2 |
| `urgent_high` | `insulin` | `30m` | | `high` | 1 |
| `high` | `insulin` | `30m` | | `high` | 2 |
| `fast_rise` | `insulin` | `30m` | `and` in range | `prevent-high` | 2 |

- Any dose or carbs in the window decides, not only the nearest.
- The glucose of a record is the newest reading of the 12 minutes before.
- The trend of a record is the newest reading less the oldest of the last 15 minutes.

### Interventions report

The report asks the `ChainRules` at the time of each intervention (`Series.At`). A rule is true if another
intervention, against what the rule names last, was 6 hours or less before.

| Name | Rule |
|---|---|
| `low_after_high` | `intervention{against="low"} and intervention{against="high"} in last 6h` |
| `high_after_low` | `intervention{against="high"} and intervention{against="low"} in last 6h` |
| `low_after_low` | `intervention{against="low"} and sum(intervention{against="low"}[6h]) >= 2` |
| `high_after_high` | `intervention{against="high"} and sum(intervention{against="high"}[6h]) >= 2` |

- If the rule is true, the report shows the intervention before.
- A rule of the same side uses `sum`, because the intervention is in its own 6 hours.
- A sequence cannot be used: a step can be at the time of the step before it, thus an intervention follows itself.
- `Series.Where` is not used: it gives one time for two interventions that are 1 millisecond apart.

## Differences from PromQL

The range functions and labels look like [PromQL](https://prometheus.io/docs/prometheus/latest/querying/basics/),
but these are different:

| Topic | PromQL | SugarQL |
|---|---|---|
| Names of functions | `last_over_time`, `sum_over_time`, `count_over_time` | `last`, `sum`, `count` |
| Result | A list of series | True or false at a time |
| `and`, `or` | Set operations on series with the same labels | Boolean. Use `With` to join metrics of one device. |
| A range | Open at its start | The two ends are in the range |
| `delta` | Stretched to the ends of the range | The newest value less the oldest |
| `predict_linear(x[15m], t)` | `t` in seconds, after the time of the query | `t` as a time: `30m`, after the newest value |
| No range | Not permitted for a range function | All the values before |
| Thresholds | Numbers in the rule | Variables: `$low` |
| Events and sequences | None | `carbs`, `in next`, `then ... within` |

## Not in the language

- A window that does not start now: "carbs 10 to 30 minutes after insulin".
- A step that must be after the step before it, not at the same time.
- `since`: "high since the last dose".
- A comparison with the value of a step before: "more carbs than the step before".
- States for a temp target and an override, as `temp_basal` and `basal` are.
- `rate`, and arithmetic between metrics.
- Custom alarms that a person writes. The engine has `Validate` (with `MaxSpan` and `MaxCost`), `VariableTypes` and
  `Periods` for them. The alarm state in `utils/alarms` has a fixed list of alarm types, and there is no setting
  for them.
