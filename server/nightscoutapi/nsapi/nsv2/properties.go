package nsv2

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/models/nightscoutmodels"
	"nighttroop.t1d.nz/models/sitemodels"
	"nighttroop.t1d.nz/server/nightscoutapi/nscollections"
	"nighttroop.t1d.nz/server/nightscoutapi/nsutils"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/display"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/limits"
	"nighttroop.t1d.nz/utils/types"
)

// PropertiesList lists the properties, or with {names} only the comma separated ones asked for, so an unknown name
// gives {} as Nightscout does
func PropertiesList(w http.ResponseWriter, r *http.Request, identity *nsutils.Identity) {
	var names []string
	if asked := chi.URLParam(r, "names"); asked != "" {
		names = strings.Split(asked, ",")
	}
	q := httputils.GetSiteContext(r.Context()).SiteDB.Queries()
	apiutils.WriteJSON(w, http.StatusOK, Properties(r.Context(), q, time.Now(), names...))
}

// Properties are the Nightscout plugin properties Nighttroop has the data for, in the plugins' shapes: all of them, or
// only those named, which reads only what they are made from
func Properties(ctx context.Context, q *sitedb.Queries, now time.Time, names ...string) map[string]any {
	asked := func(name string) bool { return len(names) == 0 || slices.Contains(names, name) }
	// The loop's newest device status, read once, and only when a property asked for is from it
	dr := sync.OnceValue(func() *sitedb.DeviceReport { return LastDeviceStatusFromPWD(q, ctx) })
	// The newest treatment of each type an age asked for is made from, all read in one query
	var ageTypes []string
	for name, types := range map[string][]string{"cage": {"Site Change"}, "iage": {"Insulin Change"}, "bage": {"Pump Battery Change"},
		"sage": {"Sensor Start", "Sensor Change"}} {
		if asked(name) {
			ageTypes = append(ageTypes, types...)
		}
	}
	last := LastOfTypes(q, ctx, ageTypes...)
	readers := map[string]func() any{
		"upbat": func() any { return GetUptimeBattery(LastBatteryStatus(q, ctx)) },
		"iob":   func() any { return GetIOB(dr()) },
		"cob":   func() any { return GetCOB(dr()) },
		"cage":  func() any { return GetAge(last["Site Change"], now) },
		"iage":  func() any { return GetAge(last["Insulin Change"], now) },
		"bage":  func() any { return GetAge(last["Pump Battery Change"], now) },
		"sage":  func() any { return GetSensorAge(last["Sensor Start"], last["Sensor Change"], now) },
		// Watch faces show the pump and the loop, from the loop's newest device status
		"pump":    func() any { return GetPump(ctx, dr(), now) },
		"openaps": func() any { return GetOpenAPS(dr(), now) },
		"loop":    func() any { return GetLoop(dr(), now) },
		// Watch faces show the basal in force, which is left out without a profile's basal, as Nightscout leaves it out
		"basal": func() any { return GetBasal(ctx, q, now) },
	}
	properties := map[string]any{}
	for name, read := range readers {
		if asked(name) {
			if property := read(); property != nil {
				properties[name] = property
			}
		}
	}
	if !asked("bgnow") && !asked("delta") && !asked("direction") {
		return properties
	}
	set := func(name string, property any) {
		if asked(name) {
			properties[name] = property
		}
	}

	// Like Nightscout, bgnow is empty, and delta and direction left out, without a reading in the last 15 minutes. One
	// dated further ahead than a clock can be is not read.
	set("bgnow", struct{}{})
	readings, err := q.CGMReadingsBefore(ctx, sitedb.CGMReadingsBeforeParams{End: now.Add(consts.MaxFutureReading).UnixMilli(), Minutes: 15, Limit: 2})
	if err != nil || len(readings) == 0 || readings[0].OccurredAt < now.Add(-15*time.Minute).UnixMilli() {
		return properties
	}
	set("bgnow", GetBucket(readings[0]))
	if direction := nightscoutmodels.TrendDirection(readings[0].Trend); direction != nil {
		label := display.Direction(direction)
		set("direction", Direction{Value: *direction, Label: label, Entity: fmt.Sprintf("&#%d;", []rune(label)[0])})
	}
	if len(readings) > 1 {
		set("delta", GetDelta(readings[0], readings[1]))
	}
	return properties
}

type UptimeBattery struct {
	Min     *BatteryStatus `json:"min,omitempty"`
	Display *string        `json:"display,omitempty"`
	Level   *float64       `json:"level,omitempty"`
	Found   *bool          `json:"found,omitempty"`
}

type BatteryStatus struct {
	Battery *float64 `json:"battery,omitempty"`
	Value   *float64 `json:"value,omitempty"`
	Display *string  `json:"display,omitempty"`
	Level   *float64 `json:"level,omitempty"`
}

type IOB struct {
	IOB          *float64 `json:"iob,omitempty"`
	BasalIOB     *float64 `json:"basaliob,omitempty"`
	TreatmentIOB *float64 `json:"treatmentIob,omitempty"`
	Display      *string  `json:"display,omitempty"`
	DisplayLine  *string  `json:"displayLine,omitempty"`
	Found        *bool    `json:"found,omitempty"`
	Source
}

type COB struct {
	COB         *float64 `json:"cob,omitempty"`
	Display     *float64 `json:"display,omitempty"`
	DisplayLine *string  `json:"displayLine,omitempty"`
	Found       *bool    `json:"found,omitempty"`
	Source
}

// Source is the device status IOB and COB came from
type Source struct {
	Mills  *int64  `json:"mills,omitempty"`
	Device *string `json:"device,omitempty"`
	Source *string `json:"source,omitempty"`
}

// Age is how long ago a component, such as the cannula, was changed, in hours
type Age struct {
	Found         bool   `json:"found"`
	TreatmentDate int64  `json:"treatmentDate"`
	Age           int64  `json:"age"`
	Days          int64  `json:"days"`
	Hours         int64  `json:"hours"`
	Display       string `json:"display"`
	DisplayLong   string `json:"displayLong,omitempty"`
}

type NotFound struct {
	Found bool `json:"found"`
}

type SensorAge struct {
	SensorStart  any    `json:"Sensor Start"`
	SensorChange any    `json:"Sensor Change"`
	Min          string `json:"min"`
}

// Bucket is Nightscout's readings at a time: bgnow, and the previous one in delta
type Bucket struct {
	Last  float64 `json:"last"`
	Mean  float64 `json:"mean"`
	Mills int64   `json:"mills"`
	SGVs  []SGV   `json:"sgvs"`
}

type SGV struct {
	ID        string   `json:"_id"`
	Mgdl      float64  `json:"mgdl"`
	Scaled    float64  `json:"scaled"`
	Mills     int64    `json:"mills"`
	Type      string   `json:"type"`
	Device    *string  `json:"device,omitempty"`
	Direction *string  `json:"direction,omitempty"`
	Noise     *float64 `json:"noise,omitempty"`
}

type Delta struct {
	Absolute     float64          `json:"absolute"`
	Mgdl         float64          `json:"mgdl"`
	Scaled       float64          `json:"scaled"`
	Display      string           `json:"display"`
	ElapsedMins  float64          `json:"elapsedMins"`
	Interpolated bool             `json:"interpolated"`
	Mean5MinsAgo float64          `json:"mean5MinsAgo"`
	Times        map[string]int64 `json:"times"`
	Previous     Bucket           `json:"previous"`
}

type Direction struct {
	Display *string `json:"display"`
	Value   string  `json:"value"`
	Label   string  `json:"label"`
	Entity  string  `json:"entity"`
}

func GetSource(dr *sitedb.DeviceReport) Source {
	source := Source{Mills: &dr.OccurredAt, Device: dr.CreatedByDeviceName}
	// A loop the code does not know has no name to give
	if name, known := map[string]string{"loop": "Loop", "openaps": "OpenAPS"}[*cmp.Or(dr.LoopName, new(""))]; known {
		source.Source = &name
	}
	return source
}

func GetIOB(dr *sitedb.DeviceReport) IOB {
	if dr == nil || dr.LoopIob == nil {
		return IOB{Found: new(false)}
	}
	return IOB{
		IOB:          dr.LoopIob,
		BasalIOB:     dr.LoopIobBasal,
		TreatmentIOB: dr.LoopIobTreatment,
		Display:      new(fmt.Sprintf("%.2f", *dr.LoopIob)),
		DisplayLine:  new(fmt.Sprintf("IOB: %.2fU", *dr.LoopIob)),
		Source:       GetSource(dr),
	}
}

func GetCOB(dr *sitedb.DeviceReport) COB {
	if dr == nil || dr.LoopCob == nil {
		return COB{Found: new(false)}
	}
	cob := math.Round(*dr.LoopCob*10) / 10
	return COB{COB: dr.LoopCob, Display: &cob, DisplayLine: new(fmt.Sprintf("COB: %vg", cob)), Source: GetSource(dr)}
}

// GetAge is shown in hours up to a day, then in days and hours, as Nightscout's age plugins do
func GetAge(event *sitedb.EventGroup, now time.Time) any {
	if event == nil {
		return NotFound{}
	}
	hours := (now.UnixMilli() - event.OccurredAt) / time.Hour.Milliseconds()
	age := Age{Found: true, TreatmentDate: event.OccurredAt, Age: hours, Days: hours / 24, Hours: hours % 24, Display: fmt.Sprintf("%dh", hours)}
	if hours > 24 {
		age.Display = fmt.Sprintf("%dd%dh", age.Days, age.Hours)
	}
	return age
}

// GetSensorAge has the ages of the last sensor start and change, and min names the latest, as the sensor's age
func GetSensorAge(lastSensorStart, lastSensorChange *sitedb.EventGroup, now time.Time) SensorAge {
	sensorAge := SensorAge{SensorStart: GetAge(lastSensorStart, now), SensorChange: GetAge(lastSensorChange, now), Min: "Sensor Start"}
	if lastSensorChange != nil && (lastSensorStart == nil || lastSensorChange.OccurredAt > lastSensorStart.OccurredAt) {
		sensorAge.Min = "Sensor Change"
	}
	for _, age := range []*any{&sensorAge.SensorStart, &sensorAge.SensorChange} {
		if found, ok := (*age).(Age); ok {
			found.DisplayLong = fmt.Sprintf("%d days %d hours", found.Days, found.Hours)
			*age = found
		}
	}
	return sensorAge
}

// GetUptimeBattery levels the battery in quarters, as Nightscout does
func GetUptimeBattery(percent *float64) UptimeBattery {
	if percent == nil {
		return UptimeBattery{Found: new(false)}
	}
	battery := *percent
	level := 25.0
	switch {
	case battery >= 95:
		level = 100
	case battery >= 55:
		level = 75
	case battery >= 30:
		level = 50
	}
	shown := fmt.Sprintf("%v%%", battery)
	return UptimeBattery{
		Min:     &BatteryStatus{Battery: &battery, Value: &battery, Display: &shown, Level: &level},
		Display: &shown,
		Level:   &level,
	}
}

func GetBucket(reading *sitedb.GlucoseReading) Bucket {
	return Bucket{Last: reading.Mgdl, Mean: reading.Mgdl, Mills: reading.OccurredAt, SGVs: []SGV{{
		ID: reading.ID, Mgdl: reading.Mgdl, Scaled: reading.Mgdl, Mills: reading.OccurredAt, Type: reading.ReadingType,
		Device: reading.CreatedByDeviceName, Direction: nightscoutmodels.TrendDirection(reading.Trend), Noise: reading.Noise,
	}}}
}

// GetDelta is the change from the previous reading, scaled to 5 minutes when they are more than 9 minutes apart
func GetDelta(recent, previous *sitedb.GlucoseReading) Delta {
	absolute := recent.Mgdl - previous.Mgdl
	elapsed := float64(recent.OccurredAt-previous.OccurredAt) / float64(time.Minute.Milliseconds())
	mgdl := absolute
	if elapsed > 9 {
		mgdl = math.Round(absolute * 5 / elapsed)
	}
	return Delta{
		Absolute: absolute, Mgdl: mgdl, Scaled: mgdl, Display: fmt.Sprintf("%+.0f", mgdl), ElapsedMins: elapsed,
		Interpolated: elapsed > 9, Mean5MinsAgo: recent.Mgdl - mgdl, Previous: GetBucket(previous),
		Times: map[string]int64{"recent": recent.OccurredAt, "previous": previous.OccurredAt},
	}
}

// Nightscout's levels of a pump value, and how recent a loop shows as looping, half Nightscout's 30 minute warning
const levelNone, levelWarn, levelUrgent, loopRecent = -3, 1, 2, 15 * time.Minute

// Pump is Nightscout's pump property: the device status's pump, and its values with labels, displays and levels
type Pump struct {
	Pump *nightscoutmodels.PumpStatus `json:"pump,omitempty"`
	Data PumpData                     `json:"data"`
}

type PumpData struct {
	Level     int        `json:"level"`
	Clock     *PumpValue `json:"clock"`
	Reservoir *PumpValue `json:"reservoir"`
	Battery   *PumpValue `json:"battery,omitempty"`
	Status    *PumpValue `json:"status,omitempty"`
	Device    PumpValue  `json:"device"`
}

type PumpValue struct {
	Value   any     `json:"value,omitempty"`
	Label   string  `json:"label"`
	Display *string `json:"display,omitempty"`
	Level   *int    `json:"level,omitempty"`
}

// LoopState is how the loop is, as Nightscout's openaps status and loop display have it
type LoopState struct {
	Symbol string `json:"symbol"`
	Code   string `json:"code"`
	Label  string `json:"label"`
}

// level sets a value's level, urgent under urgent and a warning under warn, and the pump's, the highest of its values
func (data *PumpData) level(value PumpValue, of, warn, urgent float64) *PumpValue {
	value.Level = new(map[bool]int{true: levelWarn, false: levelNone}[of < warn])
	if of < urgent {
		value.Level = new(levelUrgent)
	}
	data.Level = max(data.Level, *value.Level)
	return &value
}

// GetPump has Nightscout's levels: the clock over 30 and 60 minutes old (its minutes as negatives against them), the
// reservoir under 10 and 5 U, and the battery under 30 and 20 percent. An Omnipod knows its reservoir only under 50 U.
func GetPump(ctx context.Context, dr *sitedb.DeviceReport, now time.Time) Pump {
	data := PumpData{Level: levelNone, Device: PumpValue{Label: "Device"}}
	pump := nightscoutmodels.PumpStatus{}
	if dr == nil || dr.PumpJson == nil || json.Unmarshal([]byte(*dr.PumpJson), &pump) != nil {
		return Pump{Data: data}
	}
	data.Device.Display = dr.CreatedByDeviceName
	if clock := pump.Clock; clock != nil {
		value := PumpValue{Value: types.ISOString(clock.Time()), Label: "Last Clock", Display: new(display.TimeAgo(ctx, clock.UnixMilli(), now))}
		data.Clock = data.level(value, -now.Sub(clock.Time()).Minutes(), -30, -60)
	}
	if reservoir := pump.Reservoir.Float64p(); reservoir != nil {
		// As JavaScript's toPrecision(3)
		decimals := max(0, 2-int(math.Floor(math.Log10(math.Max(*reservoir, 1)))))
		value := PumpValue{Value: *reservoir, Label: "Reservoir", Display: new(fmt.Sprintf("%.*fU", decimals, *reservoir))}
		data.Reservoir = data.level(value, *reservoir, 10, 5)
	} else if pump.Manufacturer.Stringp() != nil && *pump.Manufacturer == "Insulet" {
		data.Reservoir = &PumpValue{Label: "Reservoir", Display: new("50+ U")}
	}
	if battery := pump.Battery; battery != nil && battery.Percent.Float64p() != nil && *battery.Percent != 0 {
		value := PumpValue{Value: *battery.Percent, Label: "Battery", Display: new(fmt.Sprintf("%v%%", *battery.Percent))}
		data.Battery = data.level(value, float64(*battery.Percent), 30, 20)
	}
	if status := pump.Status; status != nil {
		state := *cmp.Or(status.Status.Stringp(), new("normal"))
		if status.Suspended.Bool() || status.Bolusing.Bool() {
			state = map[bool]string{true: "bolusing", false: "suspended"}[status.Bolusing.Bool()]
		}
		data.Status = &PumpValue{Value: state, Label: "Status", Display: &state}
	}
	return Pump{Pump: &pump, Data: data}
}

// loopStatus is the device status's openaps or loop as sent, read once for each of its runs, nil for another loop's
func loopStatus(dr *sitedb.DeviceReport, loopName string) map[string]any {
	status := map[string]any{}
	if dr == nil || dr.LoopName == nil || *dr.LoopName != loopName || json.Unmarshal([]byte(*cmp.Or(dr.LoopStatusJson, new(""))), &status) != nil {
		return nil
	}
	return status
}

// loopRun is a loop status, or an object in it, with its moment, or nil without a time. The moment is set on a copy,
// so the status and its other runs are as sent.
func loopRun(status map[string]any, keys ...string) (map[string]any, *time.Time) {
	run := status
	for _, key := range keys {
		run, _ = run[key].(map[string]any)
	}
	at, err := types.StringToTime(fmt.Sprint(cmp.Or(run["timestamp"], run["time"])))
	if err != nil {
		return nil, nil
	}
	run = maps.Clone(run)
	run["moment"] = types.ISOString(at)
	return run, &at
}

// GetOpenAPS has the last run, the newer of the enacted and suggested, with its eventual glucose and predictions.
// Its status is not enacted, enacted or looping in the last 15 minutes, or else a warning.
func GetOpenAPS(dr *sitedb.DeviceReport, now time.Time) map[string]any {
	status := loopStatus(dr, "openaps")
	enacted, enactedAt := loopRun(status, "enacted")
	suggested, suggestedAt := loopRun(status, "suggested")
	iob, _ := loopRun(status, "iob")
	result, recent, last := map[string]any{"lastEnacted": nil, "lastNotEnacted": nil, "lastSuggested": suggested,
		"lastIOB": iob, "lastPredBGs": nil, "status": LoopState{"⚠", "warning", "Warning"}}, now.Add(-loopRecent), suggested
	if suggestedAt != nil && suggestedAt.After(recent) {
		result["status"] = LoopState{"↻", "looping", "Looping"}
	}
	if received := enacted["received"] == true || enacted["recieved"] == true; enacted != nil {
		result[map[bool]string{true: "lastEnacted", false: "lastNotEnacted"}[received]] = enacted
		if enactedAt.After(recent) {
			result["status"] = map[bool]LoopState{true: {"⌁", "enacted", "Enacted"}, false: {"x", "notenacted", "Not Enacted"}}[received]
		}
		if received && (suggestedAt == nil || enactedAt.After(*suggestedAt)) {
			last = enacted
		}
	}
	if last != nil {
		result["lastLoopMoment"], result["lastEventualBG"] = last["moment"], last["eventualBG"]
		if predBGs, ok := last["predBGs"].(map[string]any); ok {
			predBGs["moment"], result["lastPredBGs"] = last["moment"], predBGs
		}
	}
	return result
}

// GetLoop has Loop's last status, with its enacted and predicted. Its display is an error, else enacted or looping
// in the last 15 minutes, else a warning.
func GetLoop(dr *sitedb.DeviceReport, now time.Time) map[string]any {
	sent := loopStatus(dr, "loop")
	status, at := loopRun(sent)
	enacted, _ := loopRun(sent, "enacted")
	result := map[string]any{"lastLoop": status, "lastEnacted": enacted, "lastPredicted": status["predicted"],
		"lastOkMoment": status["moment"], "display": LoopState{"⚠", "warning", "Warning"}}
	switch {
	case status["failureReason"] != nil:
		result["lastOkMoment"], result["display"] = nil, LoopState{"x", "error", "Error"}
	case enacted != nil && enacted["received"] != true:
		result["display"] = LoopState{"x", "error", "Error"}
	case at != nil && at.After(now.Add(-loopRecent)):
		result["display"] = map[bool]LoopState{true: {"⌁", "enacted", "Enacted"}, false: {"↻", "looping", "Looping"}}[enacted != nil]
	}
	return result
}

// Basal is Nightscout's basal property: the basal in force, with a T when a temp basal runs, and what it is made from
type Basal struct {
	Display string       `json:"display"`
	Current CurrentBasal `json:"current"`
}

// CurrentBasal is Nightscout's getTempBasal: the profile's basal, the Temp Basal treatment running and its rate. A
// Combo Bolus's extended rate is not in the basal, as in the summary, so combobolusbasal is left out.
type CurrentBasal struct {
	Basal      float64         `json:"basal"`
	Treatment  json.RawMessage `json:"treatment,omitempty"`
	TempBasal  float64         `json:"tempbasal"`
	TotalBasal float64         `json:"totalbasal"`
}

// treatments make a Temp Basal its document, as the v1 treatments API gives it
var treatments = nscollections.NewTreatmentCollection().(interface {
	Record(model any, siteContext *httputils.SiteContext) (nsutils.Document, bool)
})

// maxTempBasalMs is the longest temp basal the site takes, so one still running is looked for
var maxTempBasalMs = func() int64 { limit, _ := limits.Of("temp_basals.DurationMinutes"); return int64(*limit.Max) * 60_000 }()

// GetBasal is the profile's basal now, and the newest Temp Basal treatment if it runs now, as the summary reads them: a
// percent is of the basal now, and a suspended pump of 0 minutes runs until a Resume Pump event or the next. It is nil when no profile has a
// basal now.
func GetBasal(ctx context.Context, q *sitedb.Queries, now time.Time) any {
	siteContext, at := httputils.GetSiteContext(ctx), now.UnixMilli()
	basals, err := sitemodels.ScheduledBasals(ctx, q, siteContext.GetSiteTimezone(), []int64{at})
	if err != nil || basals[at] == nil {
		return nil
	}
	current := CurrentBasal{Basal: *basals[at], TempBasal: *basals[at]}
	newest, err := q.SearchEventGroups(ctx, sitedb.SearchEventGroupsParams{TypeEq: new(nightscoutmodels.TempBasal.String()),
		DateGTE: new(at - maxTempBasalMs), DateLTE: &at, Limit: 1})
	if err == nil && len(newest) > 0 {
		bundle := sitedb.GetEventGroupToEventGroupsBundle(sitedb.GetEventGroupRow(*newest[0]))
		tempBasal := sitemodels.TempBasalFromDB(bundle.TempBasal)
		if tempBasal != nil && sitemodels.EndSuspends(ctx, q, at, []*sitemodels.SiteTempBasal{tempBasal}) == nil && tempBasal.Running(at) {
			treatment, _ := treatments.Record(&bundle, siteContext)
			current.Treatment, current.TempBasal = treatment.JSON(false, nil), *tempBasal.RateAt(basals[at])
		}
	}
	current.TotalBasal = current.TempBasal
	display := fmt.Sprintf("%.3fU", current.TotalBasal)
	if current.Treatment != nil {
		display = "T: " + display
	}
	return Basal{Display: display, Current: current}
}
