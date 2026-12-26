package site_settings_templ

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/grahamjenson/nighttroop/modules/sugarql"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/display"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/i18n"
)

// This file says what each alarm on the alarms page is, with the settings in effect for the signed in identity: in
// words, as its SugarQL rule with the value of each of its variables, and with an example.

// alarmValue is a variable of an alarm's rule and its value, as the page shows it
type alarmValue struct{ Name, Value string }

// alarmInfo is what the page says of an alarm
type alarmInfo struct {
	Type alarms.Type
	// On is whether the alarm is turned on for the signed in identity
	On bool
	// Describe says when it starts, Example gives values that start it, and Repeats how often it sounds
	Describe, Example, Repeats string
	// Rule is its SugarQL rule, and Values the value of each variable of the rule
	Rule   string
	Values []alarmValue
}

// alarmOf is the alarm each setting that turns one on is of
var alarmOf = map[string]alarms.Type{
	"alarm_urgent_low_enabled": alarms.UrgentLow, "alarm_low_enabled": alarms.Low, "alarm_low_prediction_enabled": alarms.PredictedLow,
	"alarm_urgent_high_enabled": alarms.UrgentHigh, "alarm_high_enabled": alarms.High, "alarm_fast_rise_enabled": alarms.FastRise,
	"alarm_fast_drop_enabled": alarms.FastDrop, "alarm_no_data_enabled": alarms.NoData, "alarm_device_battery_low_enabled": alarms.DeviceBattery,
}

// The ids of what the page says of each alarm: when it starts, and an example
var alarmWords = map[alarms.Type][2]string{
	alarms.UrgentLow:     {"site.settings.alarm_info.urgent_low", "site.settings.alarm_info.urgent_low_example"},
	alarms.Low:           {"site.settings.alarm_info.low", "site.settings.alarm_info.low_example"},
	alarms.PredictedLow:  {"site.settings.alarm_info.predicted_low", "site.settings.alarm_info.predicted_low_example"},
	alarms.UrgentHigh:    {"site.settings.alarm_info.urgent_high", "site.settings.alarm_info.urgent_high_example"},
	alarms.High:          {"site.settings.alarm_info.high", "site.settings.alarm_info.high_example"},
	alarms.FastRise:      {"site.settings.alarm_info.fast_rise", "site.settings.alarm_info.fast_rise_example"},
	alarms.FastDrop:      {"site.settings.alarm_info.fast_drop", "site.settings.alarm_info.fast_drop_example"},
	alarms.NoData:        {"site.settings.alarm_info.no_data", "site.settings.alarm_info.no_data_example"},
	alarms.DeviceBattery: {"site.settings.alarm_info.device_battery", "site.settings.alarm_info.device_battery_example"},
}

// alarmLabels are the ids of each alarm's name
var alarmLabels = map[alarms.Type]string{
	alarms.UrgentLow: "site.settings.fields.alarm_urgent_low_enabled", alarms.Low: "site.settings.fields.alarm_low_enabled",
	alarms.PredictedLow: "site.settings.fields.alarm_low_prediction_enabled", alarms.UrgentHigh: "site.settings.fields.alarm_urgent_high_enabled",
	alarms.High: "site.settings.fields.alarm_high_enabled", alarms.FastRise: "site.settings.fields.alarm_fast_rise_enabled",
	alarms.FastDrop: "site.settings.fields.alarm_fast_drop_enabled", alarms.NoData: "site.settings.fields.alarm_no_data_enabled",
	alarms.DeviceBattery: "site.settings.fields.alarm_device_battery_low_enabled",
}

// alarmNames are the ids of the names of the alarms that quiet another
var alarmNames = map[alarms.Type]string{
	alarms.UrgentLow: "site.settings.fields.alarm_urgent_low_enabled", alarms.Low: "site.settings.fields.alarm_low_enabled",
	alarms.UrgentHigh: "site.settings.fields.alarm_urgent_high_enabled",
}

// alarmInfoOf is what the page says of the alarm a setting turns on, with the settings in effect for the signed in
// identity, or nil for a setting that turns none on
func alarmInfoOf(ctx context.Context, setting string) *alarmInfo {
	kind, ok := alarmOf[setting]
	siteContext := httputils.GetSiteContext(ctx)
	if !ok || siteContext == nil {
		return nil
	}
	values := siteContext.GetSettings().Values()
	units := new(siteContext.GetSettings().GetUnits())
	glucose := func(mgdl float64) string { return display.GlucoseValue(units.FromMGDL(mgdl), units) }
	alarm := alarms.Every(values)[slices.IndexFunc(alarms.Every(values), func(a alarms.Alarm) bool { return a.Type() == kind })]
	info := &alarmInfo{Type: kind, On: alarms.TurnedOn(values, kind), Rule: alarm.Rule().String()}

	// The values the alarm's words have: its glucose in the settings' units, with one just beyond it, and its minutes
	data := i18n.Data{"Units": string(*units)}
	switch a := alarm.(type) {
	case alarms.UrgentLowAlarm:
		data["Glucose"], data["Beyond"] = glucose(a.Mgdl), glucose(a.Mgdl-4)
	case alarms.LowAlarm:
		data["Glucose"], data["Beyond"], data["Minutes"] = glucose(a.Mgdl), glucose(a.Mgdl-4), a.Minutes
	case alarms.PredictedLowAlarm:
		// Readings that fall 1.5 mg/dL a minute, to where the trend is 6 mg/dL under the low in the alarm's minutes
		newest := a.Mgdl + 1.5*float64(a.Minutes) - 6
		data["Glucose"], data["Minutes"], data["From"], data["To"], data["Predicted"] = glucose(a.Mgdl), a.Minutes, glucose(newest+1.5*15), glucose(newest), glucose(a.Mgdl-6)
	case alarms.UrgentHighAlarm:
		data["Glucose"], data["Beyond"] = glucose(a.Mgdl), glucose(a.Mgdl+4)
	case alarms.HighAlarm:
		data["Glucose"], data["Beyond"], data["Minutes"] = glucose(a.Mgdl), glucose(a.Mgdl+4), a.Minutes
	case alarms.FastRiseAlarm:
		data["Change"], data["Minutes"], data["From"], data["To"] = glucose(a.Mgdl), a.Minutes, glucose(120), glucose(120+a.Mgdl)
	case alarms.FastDropAlarm:
		data["Change"], data["Minutes"], data["From"], data["To"] = glucose(a.Mgdl), a.Minutes, glucose(180), glucose(180-a.Mgdl)
	case alarms.NoDataAlarm:
		data["Minutes"] = a.Minutes
	case alarms.DeviceBatteryAlarm:
		data["Device"], data["Percent"], data["Beyond"], data["Minutes"] = a.Device, sugarQLNumber(a.Percent), sugarQLNumber(a.Percent-5), a.Minutes
		// With no device the alarm checks nothing, and the page says to choose one
		if a.Device == "" {
			info.Describe = i18n.T(ctx, "site.settings.alarm_info.device_battery_none")
		}
	}
	if info.Describe == "" {
		info.Describe, info.Example = i18n.T(ctx, alarmWords[kind][0], data), i18n.T(ctx, alarmWords[kind][1], data)
	}
	info.Repeats = i18n.N(ctx, "site.settings.alarm_info.repeats", int(alarm.RepeatMs()/60_000))
	if quiet, ok := alarmNames[alarm.QuietedBy()]; ok {
		info.Repeats += " " + i18n.T(ctx, "site.settings.alarm_info.quiet", i18n.Data{"Name": i18n.T(ctx, quiet)})
	}

	// Each variable of the rule with its value: a glucose in the settings' units, and in the mg/dL the rule has it in
	types, vars := sugarql.VariableTypes(alarm.Rule(), sugarql.Catalog), alarm.Vars()
	for _, name := range slices.Sorted(maps.Keys(vars)) {
		shown := fmt.Sprint(vars[name])
		switch number, _ := vars[name].(float64); types[name].Name {
		case "glucose", "glucose_change":
			shown = i18n.T(ctx, "site.settings.alarm_info.value_glucose", i18n.Data{"Value": glucose(number), "Units": string(*units)})
			if *units != consts.UnitsMGDL {
				shown = i18n.T(ctx, "site.settings.alarm_info.value_glucose_rule", i18n.Data{"Value": glucose(number), "Units": string(*units), "Mgdl": sugarQLNumber(number)})
			}
		case "minutes":
			shown = i18n.N(ctx, "site.settings.alarm_info.value_minutes", int(number))
		case "percent":
			shown = i18n.T(ctx, "site.settings.alarm_info.value_percent", i18n.Data{"Value": sugarQLNumber(number)})
		case sugarql.Text.Name:
			if shown == "" {
				shown = i18n.T(ctx, "site.settings.no_device")
			}
		}
		info.Values = append(info.Values, alarmValue{Name: "$" + name, Value: shown})
	}
	return info
}

func sugarQLNumber(value float64) string { return strconv.FormatFloat(value, 'f', -1, 64) }
