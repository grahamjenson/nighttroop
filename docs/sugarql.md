# SugarQL

SugarQL is the query language for the data of a site. A rule is a SugarQL query: a short string that a person can
read. The code is in `utils/sugarql`.

| Used by | Code | Rules |
|---|---|---|
| Alarms | `utils/alarms` | [Alarms](#alarms) |
| Reasons that the Review page suggests | `utils/reasons` | [Suggested reasons](#suggested-reasons) |
| Interventions report | `ChainRules` in `utils/sugarql/catalog.go` | [Interventions report](#interventions-report) |

## How a rule is answered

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

The engine keeps no state between checks, and does no I/O. The caller fills the series.

## The data: values at their times

- A `Series` holds the values of a site from one time to another: 31 days at most.
- Each value is of a metric, at a time. A metric is a name: `glucose`, `carbs`, `insulin`.
- A value keeps its own time, to the millisecond.
- The caller can write values in any order.
- A series of 31 days with a reading each 5 minutes keeps 9,000 values (about 140 KB).
- The engine finds values with a binary search. Thus `no site_change for 10d` costs the same as a rule of
  15 minutes.
- `hour` is a metric that each time has: the hour of the day, 0 to 23, in the timezone of the series.

## Metrics: events and states

Each metric is an event or a state. A `Schema` says which. `Catalog` is the schema of the metrics below.

| | Event | State |
|---|---|---|
| What it is | A thing that occurs at one time | A value that is true at each time |
| Examples | A dose, carbs, a glucose reading, a temp basal is set | Glucose, IOB, the basal rate, a battery |
| In the series | At the time that it occurred, and at no other time | At the time that it was measured. The engine reads the newest value. |
| How long it lasts | No time: it is at one instant | Until the next value, but not longer than its hold |
| `metric` alone | It occurred at this time: `carbs` | It has a value now: `glucose` |
| `metric < 5` | It occurred at this time with this value | Its value now is this |
| No value | False. It did not occur. | Unknown. See [Answers](#answers-true-false-or-unknown). |
| Use it with | A window: `insulin in last 30m`, `no carbs within 1h`, `then` | A comparison: `glucose < 70`, `glucose > 180 for 30m` |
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
- The hold of glucose is 12 minutes, so that 1 reading that does not come does not stop a rule.
- `glucose` comes from `glucose_reading`. The caller adds the readings only.
- To ask about the readings, use the event: `no glucose_reading for 20m`, `count(glucose_reading[1h])`.
- To ask how old the newest event is, use `no ... for`: `no site_change for 3d`. There is no `age()` function.
  If the rule must be false when there is no event at all, add `count(site_change[14d]) > 0 and`.
- A thing with a duration is an event for its start and a state for its effect: `temp_basal` and `basal`.

### Load only the data that a rule reads

1. **Loaders.** Give the series a function for each metric. The series calls it one time, when a rule first reads
   the metric. If no rule reads the metric, the function does not run.

   ```go
   s := sugarql.New(from, now, location)
   s.Load("carbs", func(s *sugarql.Series) error {
   	rows, err := q.SearchFoodIntakes(ctx, s.From(), s.To()) // one query, for the time of the series
   	for _, row := range rows {
   		s.Add("carbs", row.At, row.Carbs)
   	}
   	return err
   })
   ```

2. **Rules stop early.** `carbs and insulin in last 30m` does not read insulin at a time that has no carbs. Put
   the cheap or rare metric first.
3. **A rule says what it reads.** `Metrics(rule)` gives the metrics. `Reach(rule, vars)` gives the time that the
   rule reads before and after the time it is asked at.

- `utils/siteseries` has the loaders that read the database of a site.
  - `siteseries.Last(ctx, q, length, now, location)` gives the series of the time before now.
  - It loads `glucose_reading`, `device_status`, `battery`, `charging`, `insulin`, `carbs`, `site_change`, `iob`
    and `cob`.
  - It has no loader for `basal`, `temp_basal` and `intervention`. The Interventions report adds `intervention`
    itself.
  - A reading or a device status with a time after now, from a clock that is ahead, is at the time now.
- `s.Loaded()` gives the metrics that were loaded. Use it to test that a check reads no more than necessary.
- If a loader returns an error, the rule that read its metric returns the error. So does each rule asked after it.
- Measured on a development computer: a check of the 8 glucose alarms takes about 16 microseconds after the
  readings are loaded. A check of `no site_change for 10d` or of a basal rate takes about 1 microsecond. A replay
  of 2 rules over 31 days takes about 80 milliseconds.

## The language

A rule is true or false at one time.

| Rule | It is true if |
|---|---|
| `carbs` | Carbs were eaten at this time. |
| `carbs <= 20` | Carbs were eaten at this time, and they are 20 or less. |
| `glucose < 70` | Glucose is less than 70. Glucose is a state: the newest reading, for 12 minutes at most. |
| `insulin in last 30m` | Insulin was given in the last 30 minutes. |
| `carbs in next 30m` | Carbs are eaten in the next 30 minutes. |
| `insulin within 15m` | Insulin was given 15 minutes or less before or after. |
| `glucose > 180 for 30m` | Glucose is more than 180 for all of the last 30 minutes. |
| `no glucose_reading for 20m` | No reading came for 20 minutes or more: the newest reading is 20 minutes old or older. |
| `no site_change for 3d` | The newest site change is 3 days old or older, or there is none. |
| `no glucose` | Glucose has no value: no reading stands. |
| `no insulin within 30m` | No insulin was given 30 minutes or less before or after. |
| `insulin then carbs within 20m` | Insulin was given at this time, and carbs are eaten in the next 20 minutes. |
| `insulin then carbs within 20m then glucose < 70 within 2h` | The same, and glucose is less than 70 in the 2 hours after the carbs. |
| `insulin then carbs within 2h until glucose < 70` | The same sequence, if glucose is not less than 70 between the insulin and the carbs. |
| `delta(glucose[15m]) <= -15` | Glucose fell 15 or more in the last 15 minutes. |
| `predict_linear(glucose[15m], 30m) < 70` | On the line through the last 15 minutes, glucose is less than 70 in 30 minutes. |
| `extrapolate(glucose[15m], 30m) < 70` | The same, on the line from the oldest reading of the last 15 minutes to the newest. |
| `count(glucose_reading[10m] offset 5m) > 0` | A reading came from 15 minutes before to 5 minutes before. |
| `sum(carbs[2h]) > 60` | The carbs of the last 2 hours are more than 60. |
| `absent(glucose_reading[20m])` | The same as `no glucose_reading for 20m`. |
| `no glucose_reading >= 70 for 15m` | No reading of the last 15 minutes was 70 or more. |
| `last(glucose offset 15m) < 70` | The newest reading that is 15 minutes old or older is less than 70. |
| `glucose < 70 for 15m at last glucose_reading` | The rule before `at last` was true at the time of the newest reading. |
| `battery{device="phone"} < 20` | The battery of the phone is less than 20. |
| `hour < 6` | The time is from 00:00 to 05:59. |

Join rules:

- Use `and`, `or` and `not`. `and` joins before `or`. Brackets group: `a and (b or c)`.

Functions:

- The functions are `last`, `sum`, `count`, `min`, `max`, `avg`, `delta`, `predict_linear`, `extrapolate` and
  `absent`.
- The range is in square brackets, as in Prometheus (PromQL): `glucose[15m]`.
- Without a range, a function uses all the values before: `count(glucose_reading) > 0`.
- `offset` after a range moves the range back: `[10m] offset 5m` is the 10 minutes that ended 5 minutes before.
- `extrapolate` is not a PromQL function. It is the prediction of the predicted low alarm.

Times:

- A time is `20m`, `2h` or `1d`.
- A window and a range include the two times at their ends. `carbs in last 30m` is true for carbs exactly
  30 minutes before.
- `for` is for the time or more. `no glucose_reading for 20m` is true when the newest reading is exactly
  20 minutes old.
- An event is at its own time only. Two events are almost never at the same millisecond. To ask for two events
  together, say how near they are: `carbs and insulin within 1m`.
- `at last` and a metric, after a rule, asks the rule at the time of the newest value of the metric. Use it for a
  rule that is measured by readings and not by the clock. With no value of the metric, the answer is false.

Variables:

- A variable starts with `$`: `glucose < $low`. The caller gives its value: `sugarql.Vars{"low": 70}`.
- Where a rule has a time, a variable is in minutes: `glucose < $low for $low_minutes`.
- A variable can be the value of a label: `battery{device=$device}`, with `sugarql.Vars{"device": "phone"}`. Such a
  variable is text.
- Each variable that a rule names must have a value. If one does not, each way to ask the rule returns an error:
  `no value for $low`. The engine has no defaults.
- `Variables(rule)` gives the variables that a rule names.

Limits: a rule has 1000 characters at most, brackets 20 deep at most, and a sequence of 8 steps at most.

### Types of variables

Each variable has a type. The type gives its unit and the values that it can have.

- A variable gets the type of the metric that it is compared with. `$low` in `glucose < $low` is a `glucose`.
- A time is `minutes`: `for $minutes`, `[$range]`, `within $wait`.
- A rule can state the type: `$many::count`. This is necessary only if the schema has no type for the metric.
- The engine has each value in the unit of its type. A `glucose` is always mg/dL.
- `VariableTypes(rule, schema)` gives the type of each variable. A form uses it to show a `glucose` in the unit of
  the person (mmol/L or mg/dL), and to convert the value to mg/dL before it is saved.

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
- When `Validate` checks a rule, for the numbers in the rule and for the values in `Check.Values`. `glucose < 3.9`
  is `out_of_range`, so a number in mmol/L is found. `glucose < -70` is `out_of_range` also.
- A variable that is compared as two types (`glucose < $x and carbs > $x`) is a `type_conflict`.

### Answers: true, false or unknown

A value that is not there does not make a rule true or false.

- A **state** (`glucose`, `cob`, `battery`) with no value is **unknown**. `glucose < 70` with no reading in the last
  12 minutes is unknown.
- An **event** (`carbs`, `insulin`) with no value did not occur. `carbs > 20` with no carbs is false.
- `glucose > 180 for 30m` is unknown if the series does not have the full 30 minutes.
- `and`, `or` and `not` keep unknown where the answer depends on it (Kleene logic):

  | `a` | `b` | `a and b` | `a or b` | `not a` |
  |---|---|---|---|---|
  | true | unknown | unknown | true | false |
  | false | unknown | false | unknown | true |
  | unknown | unknown | unknown | unknown | unknown |

- A rule that asks if a metric is there is never unknown: `no glucose_reading for 15m`, `no glucose`.
- Use such a rule to say what a rule does without a value: `no glucose_reading for 15m or glucose >= $low`.
- `s.Ask(rule, at, vars)` gives the answer and, if it is unknown, the metrics that have no value:
  `{Truth: Unknown, Missing: ["glucose"]}`.
- `At`, `Now`, `Where` and `Rules.First` use only a true answer. An alarm does not start on an unknown answer.

### Sequences

A sequence is steps in order. Each step after the first has the time it can be after the step before it.

```
insulin then carbs within 20m then glucose < 70 within 2h until glucose > 180
```

- A sequence is true at the time of its first step.
- A step can be at the same time as the step before it. A dose and its carbs at the same time are a sequence.
- `until` stops a sequence. If the `until` rule is true at a time between the first step and the last step, the
  sequence is not true.
- A step is one term. Use brackets for a step with `and` or `or`: `(carbs and glucose < 70) then insulin within 1h`.
- `Series.Matches` gives the time of each step:

```go
rule, _ := sugarql.Parse(`insulin then carbs within 20m`)
matches, _ := s.Matches(rule, nil)
for _, match := range matches {
	dose, carbs := match.Steps[0], match.Steps[1]
}
```

### Metrics with labels

Use labels when one name is for many things, such as the battery of each device.

```go
s.Set("battery", at, 15, "device", "phone")
s.Set("battery", at, 80, "device", "pump")
```

- `battery{device="phone"} < 20` asks about the phone only.
- `battery < 20` is true if it is true for one or more devices.
- To ask a rule that joins metrics of the same device, ask it for each device:

```go
for _, device := range s.Values("device") {
	active = active || s.With("device", device).Now(rule, vars)
}
```

### Check a rule that a person wrote

- `Parse` gives one error for a string that is not a rule. The error is a `*SyntaxError` with the position of the
  problem: `"und" is not expected (at character 14)`.
- `Validate` gives each problem as an `Issue`, in the order of the string:

```go
query, issues := sugarql.Validate("glucos < $lo and carb > 20 for 2d",
	sugarql.Check{Metrics: sugarql.Catalog, Vars: []string{"low", "high"}, MaxSpan: 24 * time.Hour})
```

| Code | At | Text | Message |
|---|---|---|---|
| `unknown_metric` | 0 | `glucos` | "glucos" is not a metric: use battery, carbs, ..., glucose, hour, ... |
| `unknown_variable` | 9 | `$lo` | $lo is not a variable: use $high, $low |
| `unknown_metric` | 17 | `carb` | "carb" is not a metric: use ... |
| `span_too_long` | 31 | `2d` | 48h is too long: a rule looks at most 24h |

- `Code` is for a message in the language of the person. `At` and `Text` are for a mark in the text field.
- The other codes are `syntax`, `unknown_function`, `unknown_type`, `type_conflict`, `out_of_range`,
  `never_known` (example: `delta` of a range that holds 1 value), `no_range` and `too_costly`.
- With a `MaxSpan`, a function must have a range. `count(glucose_reading) > 0` reads the full series, so it is
  `no_range`.
- `MaxCost` is the most minutes of data that a rule can look at for one check. `Cost(rule, vars, longest)` gives
  the number.
- A window in a window multiplies: `(glucose > 180 for 24h) for 24h` looks at 2 million minutes, so it is
  `too_costly`.

### Replay: see what a change does to history

| Call | Gives |
|---|---|
| `s.Periods(rule, vars)` | Each time that the rule was true, from its start to its end: when an alarm was active |
| `s.Compare(before, beforeVars, after, afterVars)` | Each time where the answer is different after a change |
| `rules.Compare(s, times, beforeVars, after, afterVars)` | Each record whose first true rule has a different name after a change |

Example: what if the low changes from 70 to 75?

```go
low, _ := sugarql.Parse("glucose < $low for 10m")
changes, err := s.Compare(low, sugarql.Vars{"low": 70}, low, sugarql.Vars{"low": 75})
// [{From: 12:50, To: 13:10, Before: False, After: True}]: the alarm would be active 20 minutes sooner
```

The rule can also change: compare `glucose < $low for 10m` with `glucose < $low for 20m`.

- A period has exact times. Its end is the first time that the answer is different. `carbs` is true for
  1 millisecond.
- A replay asks the rule only at the times where its answer can change: when a value that it reads comes, and
  when a hold, a range or a window of such a value ends.
- `Where` and `Matches` give one match for each period: the time that the rule starts to be true.

### See how a rule was answered

`s.Explain(rule, at, vars)` gives the answer, and for each part of the rule:

- the answer of the part, and the metrics that have no value if it is unknown;
- the time that the part was asked at, and the time that it looked at;
- the values that it read.

A control admin sees this at `/sites/<site>/sugarql` on the control site. Use it to find why an alarm did or did
not start.

### String or structs

`sugarql.Parse` reads a string into structs. Each struct has a `String()` that gives the string back.

```go
// These two are the same rule.
rule, err := sugarql.Parse("no glucose_reading for 20m")
rule := sugarql.Window{Of: sugarql.Is{Metric: "glucose_reading"}, Quant: sugarql.None, Dir: sugarql.Back,
	Span: sugarql.Span{Length: 20 * time.Minute}}
```

### Ask a rule

```go
s := sugarql.New(from, now, location)
s.Add("glucose_reading", readingTime, 104) // glucose is the newest of these
s.Add("carbs", mealTime, 45)

s.Ask(rule, at, vars)        // true, false or unknown, and the metrics that have no value
s.Now(rule, vars)            // the end of the series: an alarm
s.At(rule, recordTime, vars) // a time: a record
s.Where(rule, vars)          // each time where the rule starts to be true: a report
s.Matches(rule, vars)        // the same, with the time of each step of a sequence
s.Periods(rule, vars)        // each time where the rule is true, from its start to its end
rules.First(s, at, vars)     // the name of the first rule that is true
```

Each of these also returns an error. The error is not nil if a variable of the rule has no value, or if a loader
failed:

```go
active, err := s.Now(rule, sugarql.Vars{"low": 70})
```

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

- A check asks each rule of one series of the site, at the time now. The series is of the last 4 hours:

  ```go
  series := siteseries.Last(ctx, q, 4*time.Hour, now, location)
  for _, alarm := range alarms {
  	active, err := alarms.IsActive(alarm, series, now)
  }
  ```

- The same rules give the history of an alarm: `series.Periods(alarm.Rule(), alarm.Vars())`.
- The repeat time, the louder alarm that makes an alarm quiet, and the snooze are the state of an alarm. They are
  not in the rule. They are in `utils/alarms`.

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

- The report asks the rule of an intervention and the one before it. If the rule is true, the report shows the one
  before it.
- A rule of the same side uses `sum`, because the intervention is in its own 6 hours.
- A sequence cannot be used: a step can be at the time of the step before it, thus an intervention follows itself.
- `Series.Where` is not used: it gives one time for two interventions that are 1 millisecond apart.

## Differences from PromQL

The range functions and labels look like [PromQL](https://prometheus.io/docs/prometheus/latest/querying/basics/).
The sequences look like [EQL](https://www.elastic.co/guide/en/elasticsearch/reference/current/eql.html). The
unknown answers and the replay follow the alert engine of [Nocturne](https://github.com/nightscout/nocturne).
SugarQL uses none of their code.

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

## Not yet in the language

- A window that does not start now: "carbs 10 to 30 minutes after insulin" (STL writes `[10m,30m]`).
- A step that must be after the step before it, not at the same time: "an intervention, then a different one".
- `since`: "high since the last dose".
- A comparison with the value of a step before: "more carbs than the step before".
- More states for things that have a duration: a temp target and an override, as `temp_basal` and `basal` are.
- `rate`, and arithmetic between metrics. Add them only if a rule needs them.

## Custom alarms (later)

Not implemented. A person writes an alarm with its own variables, as one item in `settings_json`:

```json
{"name": "High after dinner", "rule": "hour >= 18 and glucose > $limit for $minutes",
 "vars": {"limit": 200, "minutes": 45}, "repeat_minutes": 30}
```

The engine has what this needs:

| Step | With |
|---|---|
| Check the rule when it is saved | `Validate(rule, Check{Metrics, Vars, Values, MaxSpan, MaxCost})`. `Values` is the alarm's `vars`. `Vars` is the names of the settings (`low`, `high`) and the names in the alarm's `vars`. |
| Show the problems in the form | Each `Issue` has a code, a message and the position in the text. |
| Show what the alarm does before it is saved | `Periods` on the last 14 days: "This alarm was active 3 times." |
| Ask the rule | `s.Now(rule, vars)` with the settings and the alarm's `vars` in one `Vars` |

Work that is necessary outside the engine:

- **The alarm state** (`utils/alarms`) has a fixed list of alarm types. It must take an alarm with an ID of its own.
- **A setting** `CustomAlarms` in `Settings`, added as `AGENTS.md` says, with a limit on the number of alarms.
- **Units.** The form uses `VariableTypes` to show and take a `glucose` in mmol/L, and converts it to mg/dL. A
  number in mmol/L in the rule (`glucose > 11.1`) is `out_of_range`: tell the person to use a variable.
- **Limits against abuse**: `MaxSpan`, `MaxCost`, the 1000 characters of a rule, and which metrics a person can read.
- **The name** is text from a person. Escape it, and limit its length.

## Next steps

Use rules for new work: the summary page (stale data, a suspended pump) and reports (time above range after a
meal).

## Open questions

- **Ranges of the types.** Is 20 to 1000 mg/dL correct for a glucose threshold? Is 500 correct for a change?
- **Where the strings live.** They are in Go code. If a person writes their own alarm as a rule, the limits on the
  length and depth of a rule, and on the time of a series, become important.
