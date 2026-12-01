# Rules over buckets (proposal)

This document proposes one format for the rules of Nighttroop. The code is in `utils/buckets`. Nothing uses it yet.

## Why

Many decisions ask the same type of question about recent data:

- An alarm: "there is no reading for 20 minutes".
- A suggestion: "insulin, then carbs 20 minutes or less after it, is a meal".

Today each rule is Go code with its own loops, windows and thresholds (`utils/alarms`, `utils/reasons`, and the
Review page handler). The rules are hard to compare, and a new rule needs new code.

With this proposal, a rule is a short string that a person can read, or the Go structs that the string parses to.

## The data: buckets

- A `Series` is a list of buckets. Each bucket is 5 minutes.
- A glucose reading sets the time of the buckets. The reading is in the middle of its bucket. Thus a reading that
  is 2 minutes early or late is in the correct bucket.
- A bucket has values of signals. A signal is a name: `glucose`, `carbs`, `insulin`, `cob`.
- The caller fills the series. The package does no I/O.

| Call | Use for | Value of a bucket | Value after the bucket |
|---|---|---|---|
| `Set(signal, at, value)` | A state: glucose, COB, IOB, battery | The newest value | It stays for 15 minutes (`Hold`) |
| `Add(signal, at, value)` | An event: carbs, insulin, a site change | The sum of the events | None |

`hour` is a signal that each bucket has: the hour of the day, 0 to 23, in the timezone of the series.

## The rule language

A rule is true or false for one bucket.

| Rule | It is true if |
|---|---|
| `carbs` | The bucket has carbs. |
| `carbs <= 20` | The carbs of the bucket are 20 or less. |
| `glucose < 70` | Glucose is less than 70. A reading is glucose for 15 minutes. |
| `insulin in last 30m` | A bucket of the last 30 minutes has insulin. |
| `carbs in next 30m` | A bucket of the next 30 minutes has carbs. |
| `insulin within 15m` | A bucket 15 minutes or less before or after has insulin. |
| `glucose > 180 for 30m` | Glucose is more than 180 in each bucket of the last 30 minutes. |
| `no glucose for 20m` | No bucket of the last 20 minutes has a reading. |
| `no insulin within 30m` | No bucket 30 minutes or less before or after has insulin. |
| `insulin then carbs within 20m` | The bucket has insulin, and a bucket of the next 20 minutes has carbs. |
| `insulin then carbs within 20m then glucose < 70 within 2h` | The same, and glucose is less than 70 in the 2 hours after the carbs. |
| `insulin then carbs within 2h until glucose < 70` | The same sequence, if glucose is not less than 70 between the insulin and the carbs. |
| `delta(glucose[15m]) <= -15` | Glucose fell 15 or more in the last 15 minutes. |
| `predict_linear(glucose[15m], 30m) < 70` | On the line through the last 15 minutes, glucose is less than 70 in 30 minutes. |
| `sum_over_time(carbs[2h]) > 60` | The carbs of the last 2 hours are more than 60. |
| `absent_over_time(glucose[20m])` | The same as `no glucose for 20m`. |
| `battery{device="phone"} < 20` | The battery of the phone is less than 20. |
| `hour < 6` | The time is from 00:00 to 05:59. |

- Join rules with `and`, `or` and `not`. Use brackets to group them.
- The functions over a range have the names and the syntax of Prometheus (PromQL): `last_over_time`,
  `sum_over_time`, `count_over_time`, `min_over_time`, `max_over_time`, `avg_over_time`, `delta`, `predict_linear`
  and `absent_over_time`. The range is in square brackets: `glucose[15m]`.
- Without a range, a function uses all the buckets before: `count_over_time(glucose) > 0`.
- A variable starts with `$`: `glucose < $low`. The caller gives its value, for example from a person's settings.
  Where a rule has a time, a variable is in minutes: `glucose < $low for $low_minutes`.
- A comparison of a signal that has no value is false.

### Sequences

A sequence is steps in order, as in Elastic EQL. Each step after the first has the time it can be after the step
before it.

```
insulin then carbs within 20m then glucose < 70 within 2h until glucose > 180
```

- A sequence is true for the bucket of its first step.
- A step can be in the same bucket as the step before it. A dose and its carbs at the same time are a sequence.
- `until` stops a sequence. If a bucket between the first step and the last step is true for the `until` rule, the
  sequence is not true.
- A sequence has 8 steps at most.
- A step is one term. Use brackets for a step with `and` or `or`: `(carbs and glucose < 70) then insulin within 1h`.
- `Series.Matches` gives the time of each step, to show what came before what:

```go
rule, _ := buckets.Parse(`intervention{against="high"} then intervention{against="low"} within 6h`)
for _, match := range s.Matches(rule, nil) {
	dose, carbs := match.Steps[0], match.Steps[1]
}
```

### Signals with labels

A signal can have labels, as a Prometheus metric has. Use labels when one name is for many things, such as the
battery of each device.

```go
s.Set("battery", at, 15, "device", "phone")
s.Set("battery", at, 80, "device", "pump")
```

- `battery{device="phone"} < 20` asks about the phone only.
- `battery < 20` is true if it is true for one or more devices.
- To ask a rule that joins signals of the same device, ask it for each device:

```go
for _, device := range s.Values("device") {
	active = active || s.With("device", device).Now(rule, vars)
}
```

### String or structs

`buckets.Parse` reads a string into structs. Each struct has a `String()` that gives the string back.

```go
// These two are the same rule.
rule, err := buckets.Parse("no glucose for 20m")
rule := buckets.Window{Of: buckets.Is{Signal: "glucose"}, Quant: buckets.None, Dir: buckets.Back,
	Span: buckets.Span{Length: 20 * time.Minute}}
```

### Ask a rule

```go
s := buckets.New(from, now, newestReading, location)
s.Set("glucose", readingTime, 104)
s.Add("carbs", mealTime, 45)

s.Now(rule, vars)           // the newest bucket: an alarm
s.At(rule, recordTime, vars) // the bucket of a time: a record
s.Where(rule, vars)          // each bucket where the rule is true: a report
s.Matches(rule, vars)        // the same, with the time of each step of a sequence
rules.First(s, at, vars)     // the name of the first rule that is true
```

## The catalog

`utils/buckets/catalog.go` has each alarm and each suggested reason of today as a rule. Its tests compare each rule
with the code of today, for the same data.

### Alarms

| Alarm | Rule |
|---|---|
| `urgent_low` | `last_over_time(glucose) < $urgent_low` |
| `low` | `glucose < $low for $low_minutes` |
| `predicted_low` | `delta(glucose[15m]) < 0 and predict_linear(glucose[15m], $predict_minutes) < $low` |
| `urgent_high` | `last_over_time(glucose) > $urgent_high` |
| `high` | `glucose > $high for $high_minutes` |
| `fast_rise` | `delta(glucose[$rise_minutes]) >= $rise` |
| `fast_drop` | `delta(glucose[$drop_minutes]) <= -$drop` |
| `no_data` | `count_over_time(glucose) > 0 and absent_over_time(glucose[$no_data_minutes])` |
| `device_battery` | `(last_over_time(battery) < $percent and not last_over_time(charging) = 1) or (count_over_time(status) > 0 and absent_over_time(status[$battery_minutes]))` |

- A rule about glucose is asked at the bucket of the newest reading (`Series.Newest`). Thus time with no reading
  does not make `low` or `high` true, as today.
- `no_data` and `device_battery` are asked at the newest bucket (`Series.Now`).
- `device_battery` is asked for each device. Its signals have the label `device`.
- The repeat time, the louder alarm that makes an alarm quiet, and the snooze are the state of an alarm. They stay
  in `utils/alarms`.

### Suggested reasons

The first rule that is true gives the reason. `alone` rules use these parts:

- Few carbs alone: `carbs <= 20 and no insulin within 30m`
- More carbs alone: `carbs > 20 and no insulin within 30m`
- A dose alone: `insulin and no carbs within 30m`

| Reason | Rule |
|---|---|
| `meal` | `insulin then carbs within 30m` |
| `meal` | `carbs then insulin within 15m` |
| `meal` | `carbs and insulin in last 30m` |
| `meal` | `insulin and carbs in last 15m` |
| `prime` | `insulin <= 2 and site_change in last 15m` |
| `low` | few carbs alone `and glucose < $low` |
| `prevent-low` | few carbs alone `and (glucose < $near_low or (delta(glucose[15m]) <= -15 and glucose <= $high))` |
| `high` | few carbs alone `and glucose > $high` |
| `meal` | more carbs alone `and not glucose < $low` |
| `high` | a dose alone `and glucose > $high` |
| `meal` | a dose alone `and cob >= 10` |
| `prevent-high` | a dose alone `and delta(glucose[15m]) >= 15 and glucose >= $low` |
| `low` | `hour < 6 and` few carbs alone `and not glucose >= 0` |
| `prevent-low` | `hour < 6 and` few carbs alone |
| `high` | `hour < 6 and` a dose alone `and not glucose >= 0` |
| `prevent-high` | `hour < 6 and` a dose alone |

### Interventions report

`ChainRules` find an intervention that another intervention followed. `Series.Matches` gives the time of each.

| Name | Rule |
|---|---|
| `low_after_high` | `intervention{against="high"} then intervention{against="low"} within 6h` |
| `high_after_low` | `intervention{against="low"} then intervention{against="high"} within 6h` |

## Differences from the code of today

The rules give the same answer as the code of today in all the tests. These differences are known:

| Topic | Today | With buckets |
|---|---|---|
| Time | To the millisecond | To the bucket. A rule of 20 minutes can be true as much as 2.5 minutes early or late. |
| A dose and its carbs | The nearest record of the other type decides | Any record in the window decides |
| Glucose of a record | The nearest reading, 15 minutes or less before or after | The newest reading of the 15 minutes before |
| Trend of a record | From the reading about 15 minutes before | The newest reading less the oldest of the last 15 minutes |
| Device battery | The battery of the newest status | The newest battery that a status had |
| Predicted low | The line from the oldest to the newest reading of 15 minutes | The least squares line through the readings of 15 minutes, as Prometheus |

## Prior work

The language takes ideas from these. It does not use their code.

| Work | What it gives | What the proposal takes |
|---|---|---|
| [PromQL](https://prometheus.io/docs/prometheus/latest/querying/basics/), the query language of Prometheus | Functions over a range of a series, labels, alert rules with a `for` time | The names and syntax of the range functions, labels, and alarm state kept out of the rule |
| [EQL](https://www.elastic.co/guide/en/elasticsearch/reference/current/eql.html), the Event Query Language of Elastic | Sequences of events with a maximum time, `until`, and the events of each match | `then ... within` for 2 or more steps, `until`, and `Matches` with the time of each step |
| Metric and signal temporal logic (MTL, STL) | `once`, `historically` and `since` over a time range, with exact meaning. Used to test artificial pancreas controllers. | `in last` (once) and `for` (historically) |
| Arden Syntax and CQL, for clinical rules | Time words that a clinician can read: "within 20 minutes following" | The words of the windows |

### Differences from PromQL

The proposal does not embed the Prometheus engine. It is a large dependency, and it parses and allocates for each
check. PromQL is also a poor fit for events: "insulin, then carbs" has no simple form in it.

| Topic | PromQL | Rules over buckets |
|---|---|---|
| Result | A list of series | True or false for a bucket |
| `and`, `or` | Set operations on series with the same labels | Boolean. Use `With` to join signals of one device. |
| A range | A time, with samples at all times | Whole buckets: the bucket and those before it |
| `delta` | Stretched to the ends of the range | The newest value less the oldest |
| `predict_linear(x[15m], t)` | `t` in seconds | `t` as a time: `30m` |
| No range | Not permitted for a range function | All the buckets before |
| Thresholds | Numbers in the rule | Variables: `$low` |
| Events and sequences | None | `carbs`, `in next`, `then ... within` |

### Differences from EQL

| Topic | EQL | Rules over buckets |
|---|---|---|
| Steps | Different events | Buckets. Two steps can be in one bucket. |
| Time | `maxspan` for the full sequence | `within` for each step, from the step before |
| A step that must not occur | `![event]` | `no ... within`, or `until` |
| Fields | `where units > 2` | A value (`insulin > 2`) and labels (`insulin{reason="high"}`) |
| Result | The events | True or false for a bucket, and with `Matches` the time of each step |

### Not yet in the language

- A window that does not start now: "carbs 10 to 30 minutes after insulin" (STL writes `[10m,30m]`).
- `since`: "high since the last dose".
- A comparison with the value of a step before: "more carbs than the step before".
- Things that have a duration, such as a temp target: "a dose during a temp target".

## Next steps

Each step is one PR. This PR is step 0.

1. Move the suggested reasons to `SuggestionRules`. Remove `reasons.Suggest` and its `Record`.
2. Move `IsActive` of each alarm to `AlarmRules`. Keep the alarm state.
3. Write the "intervention before" of the Interventions report with `ChainRules` and `Matches`.
4. Use rules for new work: the summary page (stale data, a suspended pump) and reports (time above range after a meal).

## Open questions

- **Units.** Glucose in a rule is mg/dL. Should a rule accept `3.9 mmol`?
- **Where the strings live.** In Go code now. Later, a person could write their own alarm as a rule. Then the limits
  on length and depth of a rule, and on the buckets of a series, are important.
- **Cost.** A check fills a series first. For an alarm that is the last hours of one signal. Is that fast enough for
  each site each minute?
- **Names.** Is `buckets` the correct name? Other choices: `rules`, `timeline`.
- **How much of PromQL.** `offset`, `rate` and arithmetic between signals are not in the language. Add them only if a
  rule needs them.
