package nightscoutmodels

import (
	"encoding/json"
	"log/slog"
	"time"

	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/types"
)

type DeviceStatus struct {
	Identifier *types.IdentifierString `json:"identifier,omitempty"`
	Device     *types.ShortString      `json:"device,omitempty"`

	// Uploader status
	IsCharging      *types.FlexibleBool    `json:"isCharging,omitempty"`
	Uploader        *UploaderStatus        `json:"uploader,omitempty"`
	UploaderBattery *types.FlexibleFloat64 `json:"uploaderBattery,omitempty"`

	// Pump status
	Pump *PumpStatus `json:"pump,omitempty"`

	// OpenAPS/Loop specific
	OpenAPSRaw       *json.RawMessage `json:"openaps,omitempty"`
	LoopRaw          *json.RawMessage `json:"loop,omitempty"`
	ConfigurationRaw *json.RawMessage `json:"configuration,omitempty"`
	// OverrideRaw is Loop's override in force
	OverrideRaw *json.RawMessage `json:"override,omitempty"`

	// Date is when it was, read from and written as its TimeAliases
	Date *types.DateInt `json:"-"`

	// Default String Fields
	App     *types.ShortString `json:"app,omitempty"`     // App used for the activity
	Subject *types.ShortString `json:"subject,omitempty"` // Subject of the activity

	// Non-JSON values to make mapping easier
	UtcOffsetMinutes *types.FlexibleInt64 `json:"utcOffset,omitempty"` // Minutes offset from UTC

	OpenAPS       *OpenAPSStatus  `json:"-"`
	Loop          *LoopStatus     `json:"-"`
	Configuration *map[string]any `json:"-"`
}

func (t *DeviceStatus) UnmarshalJSON(data []byte) error {
	date, offset, err := deviceStatusTimes.Read(data)
	if err != nil {
		return err
	}
	type Alias DeviceStatus
	aux := struct {
		ID *types.IdentifierString `json:"_id"`
		*Alias
	}{
		Alias: (*Alias)(t),
	}

	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}


	// Identitfiers
	if t.Identifier == nil {
		t.Identifier = aux.ID
	}

	t.Date, t.UtcOffsetMinutes = date, offset
	// Loop's pump says the phone's offset, where its UTC times do not
	if t.UtcOffsetMinutes == nil && t.Pump != nil && t.Pump.SecondsFromGMT != nil && max(*t.Pump.SecondsFromGMT, -*t.Pump.SecondsFromGMT) <= 24*60*60 {
		t.UtcOffsetMinutes = new(*t.Pump.SecondsFromGMT / 60)
	}

	// Lets do the other bits
	if t.OpenAPSRaw != nil {
		t.OpenAPS = &OpenAPSStatus{}
		err := json.Unmarshal(*t.OpenAPSRaw, t.OpenAPS)
		if err != nil {
			t.OpenAPS = nil
			slog.Warn("failed to unmarshal openaps data", "error", err)
		}
	}

	if t.LoopRaw != nil {
		t.Loop = &LoopStatus{}
		err := json.Unmarshal(*t.LoopRaw, t.Loop)
		if err != nil {
			t.Loop = nil
			slog.Warn("failed to unmarshal loop data", "error", err)
		}
	}
	if t.Date == nil {
		t.Date = loopTime(t.OpenAPS, t.Loop)
	}
	if t.ConfigurationRaw != nil {
		t.Configuration = &map[string]any{}
		err := json.Unmarshal(*t.ConfigurationRaw, t.Configuration)
		if err != nil {
			t.Configuration = nil
			slog.Warn("failed to unmarshal configuration data", "error", err)
		}
	}

	return nil
}

// loopTime is when the loop in a device status sent with no date ran, its openaps.suggested or loop timestamp, as Trio
// uploads its queued loops newest first with no created_at, and the oldest, kept as now, was read as the current one.
// One well ahead of now is not used, so a phone's bad clock cannot keep its status the newest.
func loopTime(openAPS *OpenAPSStatus, loop *LoopStatus) *types.DateInt {
	var sent *types.DateString
	if openAPS != nil && openAPS.Suggested != nil {
		sent = openAPS.Suggested.Timestamp
	}
	if sent == nil && loop != nil {
		sent = loop.Timestamp
	}
	if sent == nil || sent.Time().IsZero() || sent.Time().After(time.Now().Add(consts.MaxFutureReading)) {
		return nil
	}
	return new(types.DateInt(sent.UnixMilli()))
}

// deviceStatusTimes are when a device status was
var deviceStatusTimes = types.TimeAliases{{Name: "date", Millis: true}, {Name: "created_at"}}

func (t DeviceStatus) TimeAliases() types.TimeAliases {
	return deviceStatusTimes
}

func (t DeviceStatus) GetDevice() *string {
	return t.Device.Stringp()
}

func (t DeviceStatus) GetApp() *string {
	return t.App.Stringp()
}

func (t DeviceStatus) GetSubject() *string {
	return t.Subject.Stringp()
}

func (t DeviceStatus) GetDate() *int64 {
	return t.Date.Int64p()
}

func (t DeviceStatus) GetUtcOffsetMinutes() *int64 {
	return t.UtcOffsetMinutes.Int64p()
}

// SetUtcOffsetMinutes gives a device status sent with no offset one, as decoding it again with the offset would
func (t *DeviceStatus) SetUtcOffsetMinutes(minutes int64) {
	t.UtcOffsetMinutes = new(types.FlexibleInt64(minutes))
}

func (t DeviceStatus) GetIdentifier() *string {
	return t.Identifier.Stringp()
}

// /////
// LoopStatus
// /////
type LoopStatus struct {
	Predicted                   *LoopPrediction        `json:"predicted,omitempty"`
	Timestamp                   *types.DateString      `json:"timestamp,omitempty"`
	AutomaticDoseRecommendation *DoseRecommendation    `json:"automaticDoseRecommendation,omitempty"`
	IOB                         *LoopIOB               `json:"iob,omitempty"`
	Name                        *types.ShortString     `json:"name,omitempty"`
	COB                         *LoopCOB               `json:"cob,omitempty"`
	RecommendedBolus            *types.FlexibleFloat64 `json:"recommendedBolus,omitempty"`
	Enacted                     *EnactedDose           `json:"enacted,omitempty"`
	Version                     *types.ShortString     `json:"version,omitempty"`
}

type LoopPrediction struct {
	StartDate *types.DateString        `json:"startDate,omitempty"`
	Values    []*types.FlexibleFloat64 `json:"values,omitempty"`
}

type DoseRecommendation struct {
	BolusVolume *types.FlexibleFloat64 `json:"bolusVolume,omitempty"`
	Timestamp   *types.DateString      `json:"timestamp,omitempty"`
}

type LoopIOB struct {
	IOB       *types.FlexibleFloat64 `json:"iob,omitempty"`
	Timestamp *types.DateString      `json:"timestamp,omitempty"`
}

type LoopCOB struct {
	COB       *types.FlexibleFloat64 `json:"cob,omitempty"`
	Timestamp *types.DateString      `json:"timestamp,omitempty"`
}

type EnactedDose struct {
	Timestamp   *types.DateString      `json:"timestamp,omitempty"`
	Rate        *types.FlexibleFloat64 `json:"rate,omitempty"`
	Received    *types.FlexibleBool    `json:"received,omitempty"`
	Duration    *types.FlexibleFloat64 `json:"duration,omitempty"`
	BolusVolume *types.FlexibleFloat64 `json:"bolusVolume,omitempty"`
}

/////
// OpenAPS
/////

type OpenAPSStatus struct {
	IOB       *OpenAPSIob       `json:"iob,omitempty"`
	Suggested *OpenAPSSuggested `json:"suggested,omitempty"`
}

type OpenAPSIob struct {
	IOB      *types.FlexibleFloat64 `json:"iob,omitempty"`
	BasalIOB *types.FlexibleFloat64 `json:"basaliob,omitempty"`
	Activity *types.FlexibleFloat64 `json:"activity,omitempty"`
	Time     *types.DateString      `json:"time,omitempty"`
}

type OpenAPSSuggested struct {
	Algorithm         *types.ShortString     `json:"algorithm,omitempty"`
	RunningDynamicISF *types.FlexibleBool    `json:"runningDynamicIsf,omitempty"`
	Timestamp         *types.DateString      `json:"timestamp,omitempty"`
	BG                *types.FlexibleFloat64 `json:"bg,omitempty"`
	Tick              *types.ShortString     `json:"tick,omitempty"`
	EventualBG        *types.FlexibleFloat64 `json:"eventualBG,omitempty"`
	TargetBG          *types.FlexibleFloat64 `json:"targetBG,omitempty"`
	InsulinReq        *types.FlexibleFloat64 `json:"insulinReq,omitempty"`
	DeliverAt         *types.DateString      `json:"deliverAt,omitempty"`
	SensitivityRatio  *types.FlexibleFloat64 `json:"sensitivityRatio,omitempty"`
	Reason            *types.ShortString     `json:"reason,omitempty"`
	Duration          *types.FlexibleInt64   `json:"duration,omitempty"`
	Rate              *types.FlexibleFloat64 `json:"rate,omitempty"`
	PredBGs           *OpenAPSPredBGs        `json:"predBGs,omitempty"`
	COB               *types.FlexibleFloat64 `json:"COB,omitempty"`
	IOB               *types.FlexibleFloat64 `json:"IOB,omitempty"`
	VariableSens      *types.FlexibleFloat64 `json:"variable_sens,omitempty"`
	ConsoleLog        []*types.ShortString   `json:"consoleLog,omitempty"`
	ConsoleError      []*types.ShortString   `json:"consoleError,omitempty"`
	IsfMgdlForCarbs   *types.FlexibleFloat64 `json:"isfMgdlForCarbs,omitempty"`
}

type OpenAPSPredBGs struct {
	IOB []*types.FlexibleFloat64 `json:"IOB,omitempty"`
	ZT  []*types.FlexibleFloat64 `json:"ZT,omitempty"`
}

// ////
// Pump
// ////

type PumpStatus struct {
	Battery        *PumpBattery           `json:"battery,omitempty"`
	Clock          *types.DateString      `json:"clock,omitempty"`
	Extended       *PumpExtended          `json:"extended,omitempty"`
	Reservoir      *types.FlexibleFloat64 `json:"reservoir,omitempty"`
	Status         *PumpStatusInfo        `json:"status,omitempty"`
	Bolusing       *types.FlexibleBool    `json:"bolusing,omitempty"`
	SecondsFromGMT *types.FlexibleInt64   `json:"secondsFromGMT,omitempty"`
	Manufacturer   *types.ShortString     `json:"manufacturer,omitempty"`
	PumpID         *types.ShortString     `json:"pumpID,omitempty"`
	Model          *types.ShortString     `json:"model,omitempty"`
	Suspended      *types.FlexibleBool    `json:"suspended,omitempty"`
	// Trio's smallest bolus step, which LoopFollow uses for remote boluses
	BolusIncrement *types.FlexibleFloat64 `json:"bolusIncrement,omitempty"`
}

type PumpBattery struct {
	Percent *types.FlexibleFloat64 `json:"percent,omitempty"`
	Voltage *types.FlexibleFloat64 `json:"voltage,omitempty"`
	// Trio's battery level, e.g. normal or low, and whether to show it
	String  *types.ShortString  `json:"string,omitempty"`
	Display *types.FlexibleBool `json:"display,omitempty"`
}

type PumpExtended struct {
	Version               *types.ShortString     `json:"Version,omitempty"`
	ActiveProfile         *types.ShortString     `json:"ActiveProfile,omitempty"`
	TempBasalAbsoluteRate *types.FlexibleFloat64 `json:"TempBasalAbsoluteRate,omitempty"`
	TempBasalStart        *types.ShortString     `json:"TempBasalStart,omitempty"`
	TempBasalRemaining    *types.FlexibleInt64   `json:"TempBasalRemaining,omitempty"`
	LastBolus             *types.ShortString     `json:"LastBolus,omitempty"`
	LastBolusAmount       *types.FlexibleFloat64 `json:"LastBolusAmount,omitempty"`
	BaseBasalRate         *types.FlexibleFloat64 `json:"BaseBasalRate,omitempty"`
}

type PumpStatusInfo struct {
	Status    *types.ShortString  `json:"status,omitempty"`
	Bolusing  *types.FlexibleBool `json:"bolusing,omitempty"`
	Suspended *types.FlexibleBool `json:"suspended,omitempty"`
	Timestamp *types.DateString   `json:"timestamp,omitempty"`
}

// ///
// Uploader
// ///
type UploaderStatus struct {
	Battery    *types.FlexibleInt64 `json:"battery,omitempty"`
	IsCharging *types.FlexibleBool  `json:"isCharging,omitempty"`
	Name       *types.ShortString   `json:"name,omitempty"`
	Timestamp  *types.DateString    `json:"timestamp,omitempty"`
	// A Dexcom transmitter's, as xDrip+ sends it as its own device status: its days in use and their estimate, its
	// status, battery voltages, resistance and its status, temperature, when it was last queried, and its type
	Days             *types.FlexibleFloat64 `json:"days,omitempty"`
	DaysEstimate     *types.ShortString     `json:"daysEstimate,omitempty"`
	Status           *types.ShortString     `json:"status,omitempty"`
	VoltageA         *types.FlexibleFloat64 `json:"voltagea,omitempty"`
	VoltageB         *types.FlexibleFloat64 `json:"voltageb,omitempty"`
	Resistance       *types.FlexibleFloat64 `json:"resistance,omitempty"`
	ResistanceStatus *types.ShortString     `json:"resistance_status,omitempty"`
	Temperature      *types.FlexibleFloat64 `json:"temperature,omitempty"`
	LastQueried      *types.FlexibleInt64   `json:"lastQueried,omitempty"`
	Type             *types.ShortString     `json:"type,omitempty"`
}
