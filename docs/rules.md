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
| `delta(glucose, 15m) <= -15` | Glucose fell 15 or more in the last 15 minutes. |
| `ahead(glucose, 30m) < 70` | At its trend of the last 15 minutes, glucose is less than 70 in 30 minutes. |
| `sum(carbs, 2h) > 60` | The carbs of the last 2 hours are more than 60. |
| `hour < 6` | The time is from 00:00 to 05:59. |

- Join rules with `and`, `or` and `not`. Use brackets to group them.
- The functions are `last`, `sum`, `count`, `min`, `max`, `avg`, `delta` and `ahead`. Without a time, a function
  uses all the buckets before: `count(glucose) > 0`.
- A variable starts with `$`: `glucose < $low`. The caller gives its value, for example from a person's settings.
  Where a rule has a time, a variable is in minutes: `glucose < $low for $low_minutes`.
- A comparison of a signal that has no value is false.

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
rules.First(s, at, vars)     // the name of the first rule that is true
```

## The catalog

`utils/buckets/catalog.go` has each alarm and each suggested reason of today as a rule. Its tests compare each rule
with the code of today, for the same data.

### Alarms

| Alarm | Rule |
|---|---|
| `urgent_low` | `last(glucose) < $urgent_low` |
| `low` | `glucose < $low for $low_minutes` |
| `predicted_low` | `delta(glucose, 15m) < 0 and ahead(glucose, $predict_minutes) < $low` |
| `urgent_high` | `last(glucose) > $urgent_high` |
| `high` | `glucose > $high for $high_minutes` |
| `fast_rise` | `delta(glucose, $rise_minutes) >= $rise` |
| `fast_drop` | `delta(glucose, $drop_minutes) <= -$drop` |
| `no_data` | `count(glucose) > 0 and no glucose for $no_data_minutes` |
| `device_battery` | `(last(battery) < $percent and not last(charging) = 1) or (count(status) > 0 and no status for $battery_minutes)` |

- A rule about glucose is asked at the bucket of the newest reading (`Series.Newest`). Thus time with no reading
  does not make `low` or `high` true, as today.
- `no_data` and `device_battery` are asked at the newest bucket (`Series.Now`).
- The repeat time, the louder alarm that makes an alarm quiet, and the snooze are the state of an alarm. They stay
  in `utils/alarms`.

### Suggested reasons

The first rule that is true gives the reason. `alone` rules use these parts:

- Few carbs alone: `carbs <= 20 and no insulin within 30m`
- More carbs alone: `carbs > 20 and no insulin within 30m`
- A dose alone: `insulin and no carbs within 30m`

| Reason | Rule |
|---|---|
| `meal` | `carbs and (insulin within 15m or insulin in last 30m)` |
| `meal` | `insulin and (carbs within 15m or carbs in next 30m)` |
| `prime` | `insulin <= 2 and site_change in last 15m` |
| `low` | few carbs alone `and glucose < $low` |
| `prevent-low` | few carbs alone `and (glucose < $near_low or (delta(glucose, 15m) <= -15 and glucose <= $high))` |
| `high` | few carbs alone `and glucose > $high` |
| `meal` | more carbs alone `and not glucose < $low` |
| `high` | a dose alone `and glucose > $high` |
| `meal` | a dose alone `and cob >= 10` |
| `prevent-high` | a dose alone `and delta(glucose, 15m) >= 15 and glucose >= $low` |
| `low` | `hour < 6 and` few carbs alone `and not glucose >= 0` |
| `prevent-low` | `hour < 6 and` few carbs alone |
| `high` | `hour < 6 and` a dose alone `and not glucose >= 0` |
| `prevent-high` | `hour < 6 and` a dose alone |

## Differences from the code of today

The rules give the same answer as the code of today in all the tests. These differences are known:

| Topic | Today | With buckets |
|---|---|---|
| Time | To the millisecond | To the bucket. A rule of 20 minutes can be true as much as 2.5 minutes early or late. |
| A dose and its carbs | The nearest record of the other type decides | Any record in the window decides |
| Glucose of a record | The nearest reading, 15 minutes or less before or after | The newest reading of the 15 minutes before |
| Trend of a record | From the reading about 15 minutes before | The newest reading less the oldest of the last 15 minutes |
| Device battery | The battery of the newest status | The newest battery that a status had |

## Next steps

Each step is one PR. This PR is step 0.

1. Move the suggested reasons to `SuggestionRules`. Remove `reasons.Suggest` and its `Record`.
2. Move `IsActive` of each alarm to `AlarmRules`. Keep the alarm state.
3. Write the Interventions report with `Where`: "a low intervention 6 hours or less after a high intervention".
4. Use rules for new work: the summary page (stale data, a suspended pump) and reports (time above range after a meal).

## Open questions

- **Units.** Glucose in a rule is mg/dL. Should a rule accept `3.9 mmol`?
- **Where the strings live.** In Go code now. Later, a person could write their own alarm as a rule. Then the limits
  on length and depth of a rule, and on the buckets of a series, are important.
- **Cost.** A check fills a series first. For an alarm that is the last hours of one signal. Is that fast enough for
  each site each minute?
- **Names.** Is `buckets` the correct name? Other choices: `rules`, `timeline`.
