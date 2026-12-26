# SugarQL

SugarQL is the query language for the data of a site. A rule is a SugarQL query: a string that is true, false or
unknown at one time. The engine is a Go module of its own,
`modules/sugarql`. It keeps no state and does no I/O.

| Used by | Code | Rules |
|---|---|---|
| Alarms | `utils/alarms` | [Alarms](#alarms) |
| Reasons that the Review page suggests | `utils/reasons` | [Suggested reasons](#suggested-reasons) |
| Interventions report | `ChainRules` in `utils/reasons/chain.go` | [Interventions report](#interventions-report) |

The language, the metrics and the Go calls are in the README of the module:
[modules/sugarql/README.md](../modules/sugarql/README.md). This document has the rules of the server.

## How the server uses it

- `utils/siteseries` has the loaders that read the database of a site (`siteseries.Last`, `siteseries.Before`).
  - It loads `glucose_reading`, `device_status`, `battery`, `charging`, `insulin`, `carbs`, `site_change`, `iob`
    and `cob`.
  - It has no loader for `basal`, `temp_basal` and `intervention`. The Interventions report adds `intervention`
    itself.
  - A reading or a device status with a time after now, from a clock that is ahead, is at the time now.
- A control admin sees `Explain` at `/sites/<site>/sugarql` on the control site. Use it to find why an alarm did
  or did not start.
- The alarm state in `utils/alarms` has a fixed list of alarm types. There is no setting for a rule that a person
  writes.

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
- A check does not ask the rules of the readings while a backlog of old readings arrives. See "Backlog of old
  readings" in `docs/alarms.md`.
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
