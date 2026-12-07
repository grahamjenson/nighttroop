package nscollections

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/models/nightscoutmodels"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/types"
)

// series is n numbers as a loop sends its predictions, each from of
func series(n int, of func(i int) any) []any {
	values := make([]any, n)
	for i := range values {
		values[i] = of(i)
	}
	return values
}

// spaced is n numbers of one decimal in one line, as AAPS logs its predicted carb impacts
func spaced(n int) string {
	values := make([]string, n)
	for i := range values {
		values[i] = fmt.Sprintf("%.1f", 12.5-float64(i)/5)
	}
	return strings.Join(values, " ")
}

// aapsResult is the largest result of AAPS's SMB algorithm with dynamic ISF and carbs on board, as its RT is
// serialised (core/interfaces aps/RT.kt, plugins/aps openAPSSMB/DetermineBasalSMB.kt, 4.0.1): each prediction of 48
// glucoses, the reason of a microbolus with a low temp, and every line of its console log and console error
func aapsResult() map[string]any {
	glucoses := func(start int) []any { return series(48, func(i int) any { return start + i*3 }) }
	return map[string]any{
		"algorithm": "SMB", "runningDynamicIsf": true, "timestamp": "2026-12-07T12:15:00.000Z", "temp": "absolute", "bg": 248.0,
		"tick": "+12", "eventualBG": 312.0, "targetBG": 100.0, "insulinReq": 2.35, "carbsReq": 25, "carbsReqWithin": 45, "units": 0.6,
		"deliverAt": "2026-12-07T12:15:00.000Z", "sensitivityRatio": 1.2000000000000002, "duration": 30, "rate": 0.0,
		"COB": 62.5, "IOB": 3.4560000000000004, "variable_sens": 38.400000000000006, "isfMgdlForCarbs": 41.300000000000004,
		"predBGs": map[string]any{"IOB": glucoses(248), "ZT": glucoses(240), "COB": glucoses(250), "UAM": glucoses(249)},
		"reason": "COB: 62.5, Dev: 105, BGI: -6.5, ISF: 38.4, CR: 8.5, Target: 100, minPredBG 198, minGuardBG 142, IOBpredBG 151, " +
			"COBpredBG 312, UAMpredBG 287; 25 add'l carbs req w/in 45m; Eventual BG 312 >= 100, max_iob 12.5, adj. req. rate: 6.2 to maxSafeBasal: 4.8, " +
			"temp 1.2 < 4.8U/hr. Microbolusing 0.6U. Waiting 3m 0s to microbolus again. insulinReq 2.35; maxBolus 1.5; setting 30m low temp of 0.0U/h. ",
		"consoleLog": []any{"Autosens ratio: 1.2000000000000002; ", "Adjusting basal from 0.85 to 1.02; ", "target_bg from 100.0 to 92.0; ",
			"ISF from 46.1 to 38.400000000000006", "Adjusting targets for high BG: min_bg from 100.0 to 92.0; ", "target_bg from 100.0 to 92.0; ",
			"EventualBG is 312.0 ;", "Future state sensitivity is 31.200000000000003 based on eventual and current bg due to flat glucose level above target",
			"minPredBG: 198.0 minIOBPredBG: 151.0 minZTGuardBG: 142.0", " minCOBPredBG: 251.0", " minUAMPredBG: 233.0"},
		"consoleError": []any{"SMB enabled for COB of 62.5", "---------------------------------------------------------", " Dynamic ISF version 2.0 ",
			"---------------------------------------------------------", "TDD weighted average: 48.300000000000004", "CR:8.5", "max_bg from 100.0 to 92.0",
			"Threshold set from 65.0 to 70.0; ", "profile.sens: 46.1, sens: 38.400000000000006, CSF: 4.517647058823529",
			"Limiting carb impact from 21.5 to 11.294117647058822 mg/dL/5m ( 30.0 g/h )",
			"Last carbs 95.0minutes ago; remainingCATime:3.5833333333333335hours;37.0% carbs absorbed",
			"remainingCarbs=39.375 remainingCATime=3.5833333333333335 profile.remainingCarbsCap=90 csf=4.517647058823529",
			"Carb Impact: 11.3 mg/dL per 5m; CI Duration: 3.9 hours; remaining CI (~2h peak): 8.3 mg/dL per 5m",
			"intervals=42.0 remainingCIpeak=8.270833333333334", "predCIs (mg/dL/5m):" + spaced(48), "remainingCIs:      " + spaced(48),
			"UAM Impact: 11.3 mg/dL per 5m; UAM Duration: 3.1 hours", " avgPredBG: 281.0 COB: 62.5 / 100.0",
			"BG projected to remain above 92.0 for 240 minutes", "BG projected to remain above 70.0 for 240 minutes",
			"naive_eventualBG: 115.0 bgUndershoot: -220.0 zeroTempDuration 240 zeroTempEffect: 157.0 carbsReq: 25.0",
			"IOB 3.4560000000000004 > COB 62.5; mealInsulinReq = 7.352941176470588",
			"profile.maxUAMSMBBasalMinutes: 30 profile.current_basal: 1.02", "profile.maxSMBBasalMinutes: 30 profile.current_basal: 1.02",
			"naive_eventualBG 115.0,30m 0.0U/h temp needed; last bolus 3.2m ago; maxBolus: 1.5"},
	}
}

// The largest loop status each loop app sends, with every prediction as long as the app makes it, as their
// openaps or loop object
func largestLoopStatuses() map[string]string {
	aapsIOB := map[string]any{"iob": 3.4560000000000004, "basaliob": -0.2350000000000001, "activity": 0.045600000000000004,
		"time": "2026-12-07T12:15:00.000Z"}
	enacted := aapsResult()
	enacted["received"], enacted["smb"] = true, 0.6
	enacted["requested"] = map[string]any{"duration": 30, "rate": 0.0, "temp": "absolute", "smb": 0.6}
	// Trio's Determination (Trio/Sources/Models/Determination.swift), suggested and enacted
	trio := func(id string) map[string]any {
		glucoses := func(start int) []any { return series(48, func(i int) any { return start + i*3 }) }
		return map[string]any{"id": id, "units": 0.6, "insulinReq": 2.35, "eventualBG": 312, "sensitivityRatio": 1.2, "rate": 0, "duration": 30,
			"IOB": 3.456, "COB": 62.5, "predBGs": map[string]any{"IOB": glucoses(248), "ZT": glucoses(240), "COB": glucoses(250), "UAM": glucoses(249)},
			"deliverAt": "2026-12-07T12:15:00.000Z", "carbsReq": 25, "temp": "absolute", "bg": 248, "reservoir": 150.5,
			"timestamp": "2026-12-07T12:15:00.000Z", "ISF": 38.4, "current_target": 100, "TDD": 48.3, "minDelta": 9.5, "expectedDelta": -6.5,
			"minGuardBG": 142, "minPredBG": 198, "threshold": 70, "CR": 8.5, "received": true, "reason": aapsResult()["reason"].(string) +
				"TDD: 48.3 U, 24h avg: 46.1 U, Dynamic ISF/CR: On/On, Logarithmic formula, AF: 0.8, Basal ratio: 1.2, SMB Ratio: 0.5"}
	}
	trioIOB := map[string]any{"iob": 3.456, "activity": 0.0456, "basaliob": -0.235, "bolusiob": 3.691, "netbasalinsulin": -0.4, "bolusinsulin": 8.5,
		"lastBolusTime": 1796645700000, "time": "2026-12-07T12:15:00.000Z",
		"iobWithZeroTemp": map[string]any{"iob": 3.456, "activity": 0.0456, "basaliob": -0.235, "bolusiob": 3.691, "netbasalinsulin": -0.4,
			"bolusinsulin": 8.5, "time": "2026-12-07T12:15:00.000Z"},
		"lastTemp": map[string]any{"rate": 1.2, "timestamp": "2026-12-07T12:04:00.000Z", "started_at": "2026-12-07T12:04:00.000Z", "date": 1796645040000, "duration": 30}}
	// Loop predicts to the end of its insulin, 6 hours, and of its carbs: 80 glucoses, here with every digit of a double
	loop := map[string]any{"name": "Loop", "version": "3.6.0", "timestamp": "2026-12-07T12:15:00Z",
		"predicted":                   map[string]any{"startDate": "2026-12-07T12:15:00Z", "values": series(80, func(i int) any { return 248.12345678901234 + float64(i)/7 })},
		"automaticDoseRecommendation": map[string]any{"bolusVolume": 0.6, "timestamp": "2026-12-07T12:15:00Z", "tempBasalAdjustment": map[string]any{"rate": 0.65, "duration": 30}},
		"iob":                         map[string]any{"iob": 3.4560000000000004, "timestamp": "2026-12-07T12:15:00Z"},
		"cob":                         map[string]any{"cob": 62.509479629076267, "timestamp": "2026-12-07T12:15:00Z"}, "recommendedBolus": 2.35,
		"enacted":       map[string]any{"timestamp": "2026-12-07T12:15:00Z", "rate": 0.65, "received": true, "duration": 30, "bolusVolume": 0.6},
		"failureReason": "Pump communication error: the pod did not respond to the command in time. Move the phone closer to the pod and try again."}
	statuses := map[string]any{
		"aaps suggested":             map[string]any{"suggested": aapsResult(), "iob": aapsIOB},
		"aaps suggested and enacted": map[string]any{"suggested": aapsResult(), "enacted": enacted, "iob": aapsIOB},
		"trio suggested and enacted": map[string]any{"suggested": trio("0C8D2E57-5D0E-4C8A-9B3B-0B5E7C1D2F01"), "enacted": trio("0C8D2E57-5D0E-4C8A-9B3B-0B5E7C1D2F02"),
			"iob": trioIOB, "version": "0.6.0", "recommendedBolus": 2.35, "dosingMode": "closed"},
		"loop": loop,
	}
	sent := map[string]string{}
	for name, status := range statuses {
		raw, _ := json.Marshal(status)
		sent[name] = string(raw)
	}
	return sent
}

// The largest loop status each loop app sends is kept whole, as sent, with its IOB and COB. AAPS's is the largest:
// with a suggested and an enacted result it is over 8 KB, which the column did not take before its limit was 16384.
func TestTheLargestLoopStatusIsKeptWhole(t *testing.T) {
	siteContext, q := mergeSite(t, consts.UnitsMGDL)
	statuses := NewDeviceStatusCollection()
	limit, _ := sitedb.ColumnLimitOf("device_reports", "LoopStatusJson")
	sizes := map[string]int{}
	for name, status := range largestLoopStatuses() {
		object := consts.LoopNameOpenAPS
		if name == "loop" {
			object = consts.LoopNameLoop
		}
		refused, left, _ := checked(deviceStatuses, `{"device":"`+name+`","`+object+`":`+status+`}`)
		require.Empty(t, refused, name)
		require.Empty(t, left, "%s: nothing of the status is left out", name)
		created, _, httpErr := statuses.Create(t.Context(), siteContext, decode(t, `{"device":"`+name+`","`+object+`":`+status+`}`))
		require.Nil(t, httpErr, name)
		report, err := q.GetDeviceReport(t.Context(), sitedb.GetDeviceReportParams{ID: created.Identifier()})
		require.NoError(t, err)
		require.NotNil(t, report.LoopStatusJson, name)
		require.JSONEq(t, status, *report.LoopStatusJson, name)
		require.Equal(t, object, *report.LoopName)
		require.InDelta(t, 3.456, *report.LoopIob, 0.001, name)
		require.InDelta(t, 62.5, *report.LoopCob, 0.01, name)
		sizes[name] = len(*report.LoopStatusJson)
		// The largest is no more than about half of what the column takes
		require.Less(t, sizes[name], limit.MaxLength*11/20, name)
	}
	require.Equal(t, map[string]int{"aaps suggested": 4138, "aaps suggested and enacted": 8248, "trio suggested and enacted": 4139, "loop": 2162}, sizes)

	// A status over the limit is kept without what is left out of it: one field when that is enough, else all of it,
	// with its IOB and COB
	var large map[string]any
	require.NoError(t, json.Unmarshal([]byte(largestLoopStatuses()["aaps suggested and enacted"]), &large))
	large["suggested"].(map[string]any)["reason"] = strings.Repeat("r", 9000)
	raw, _ := json.Marshal(large)
	_, left, _ := checked(deviceStatuses, `{"device":"a","openaps":`+string(raw)+`}`)
	require.Len(t, left, 1)
	require.Contains(t, left[0], "must be at most 16384 characters")
	large["enacted"].(map[string]any)["reason"] = strings.Repeat("r", 17000)
	large["suggested"].(map[string]any)["reason"] = strings.Repeat("r", 17000)
	raw, _ = json.Marshal(large)
	_, left, _ = checked(deviceStatuses, `{"device":"a","openaps":`+string(raw)+`}`)
	require.Len(t, left, 1)
	require.Contains(t, left[0], "openaps must be at most 16384 characters")
}

// The site DB takes any reading type, so each writer of a glucose reading is what stops one the code does not know:
// an entry, and a treatment's glucose, are not created or rewritten with one
func TestAReadingIsNotWrittenWithATypeTheCodeDoesNotKnow(t *testing.T) {
	siteContext, q := mergeSite(t, consts.UnitsMGDL)
	ctx, unknown := t.Context(), nightscoutmodels.EntryType("cal")
	entry := nightscoutmodels.Entry{Type: &unknown, Mgdl: ptr(types.FlexibleFloat64(120)), Date: ptr(types.DateInt(1000))}
	_, err := EntriesCollection{}.CreateModel(q, ctx, entry, nightscoutmodels.ConverterContext{}, nil)
	require.ErrorContains(t, err, `unknown type "cal"`)
	stored, err := q.CreateGlucoseReading(ctx, sitedb.CreateGlucoseReadingParams{ID: "cgm", Mgdl: 120, ReadingType: "sgv", OccurredAt: 1000, CreatedByIdentityName: "phone"})
	require.NoError(t, err)
	_, err = EntriesCollection{}.RewriteModel(q, ctx, entry, nil, stored, nightscoutmodels.ConverterContext{})
	require.ErrorContains(t, err, `unknown type "cal"`)
	_, err = glucoseReadings.create(q, ctx, sitedb.CreateGlucoseReadingParams{ID: "wizard", Mgdl: 120, ReadingType: "cal", OccurredAt: 1000, CreatedByIdentityName: "phone"})
	require.ErrorContains(t, err, `unknown type "cal"`)
	_, err = glucoseReadings.rewrite(q, ctx, "cgm", sitedb.CreateGlucoseReadingParams{Mgdl: 120, ReadingType: "cal", OccurredAt: 1000, CreatedByIdentityName: "phone"})
	require.ErrorContains(t, err, `unknown type "cal"`)
	rows, err := q.SearchGlucoseReadings(ctx, sitedb.SearchGlucoseReadingsParams{Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "sgv", rows[0].ReadingType)

	// Each type the code knows is written: an entry's, and a treatment's glucose
	created, _, httpErr := NewEntriesCollection().Create(ctx, siteContext, decode(t, `{"type":"mbg","mbg":101,"date":2000}`))
	require.Nil(t, httpErr)
	require.Equal(t, "mbg", created.Fields(false)["type"])
	_, err = glucoseReadings.create(q, ctx, sitedb.CreateGlucoseReadingParams{ID: "wizard", Mgdl: 120, ReadingType: string(consts.ReadingTypeTreatment), OccurredAt: 1000, CreatedByIdentityName: "phone"})
	require.NoError(t, err)
}
