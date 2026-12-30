package nightscoutmodels

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/types"
)

////
// Models
////

type Treatment struct {
	Identifier *types.IdentifierString `json:"identifier,omitempty"`

	EventType *TreatmentEventType `json:"eventType,omitempty"`

	Name *types.ShortString `json:"name,omitempty"` // Name of the activity

	// Glucose
	Glucose     *types.FlexibleFloat64 `json:"glucose,omitempty"`
	GlucoseType *GlucoseType           `json:"glucoseType,omitempty"` // "Sensor", "Finger", "Manual", or as sent

	// Nutrition
	Carbs                 *types.FlexibleFloat64 `json:"carbs,omitempty"`
	Protein               *types.FlexibleFloat64 `json:"protein,omitempty"`
	Fat                   *types.FlexibleFloat64 `json:"fat,omitempty"`
	FoodType              *types.ShortString     `json:"foodType,omitempty"` // Type of food
	AbsorptionTimeMinutes *types.FlexibleInt64   `json:"absorptionTime,omitempty"`
	Category              *types.ShortString     `json:"category,omitempty"`
	Subcategory           *types.ShortString     `json:"subcategory,omitempty"`
	PreBolus              *types.FlexibleFloat64 `json:"preBolus,omitempty"`
	// additional
	Fibre    *types.FlexibleFloat64 `json:"fibre,omitempty"`
	Energy   *types.FlexibleFloat64 `json:"energy,omitempty"`
	Portions *types.FlexibleFloat64 `json:"portions,omitempty"`

	// Insulin
	Insulin  *types.FlexibleFloat64 `json:"insulin,omitempty"`
	SplitNow *types.FlexibleFloat64 `json:"splitNow,omitempty"`
	SplitExt *types.FlexibleFloat64 `json:"splitExt,omitempty"`
	// EnteredInsulin is a Combo Bolus's insulin in all, and Relative the units an hour of the part extended, as
	// Nightscout's careportal and AAPS send them; its insulin is the part given at once
	EnteredInsulin *types.FlexibleFloat64 `json:"enteredinsulin,omitempty"`
	Relative       *types.FlexibleFloat64 `json:"relative,omitempty"`
	// ExtendedDose is a Combo Bolus's units given over ExtendedDurationMs after its insulin, kept on its dose
	ExtendedDose       *types.FlexibleFloat64 `json:"-"`
	ExtendedDurationMs *int64                 `json:"-"`
	// additional: a bolus's type, e.g. SMB, or AAPS's temp basal's, e.g. PUMP_SUSPEND
	Type *types.ShortString `json:"type,omitempty"`
	// Automatic is a bolus a loop gave, as LoopFollow shows one as an SMB. Loop sends it, and an SMB (IsSMB) is saved
	// with it, so a dose a loop gave is automatic whichever app sent it
	Automatic *bool `json:"automatic,omitempty"`
	// IsBasalInsulin is AAPS's bolus of basal insulin, and ICfg the insulin AAPS says a bolus or profile switch was
	// given with, given back as sent, as AAPS takes a bolus without them as not basal, of the insulin in its settings
	IsBasalInsulin *bool          `json:"isBasalInsulin,omitempty"`
	ICfg           *InsulinConfig `json:"icfg,omitempty"`
	// BolusCalculatorResult is AAPS's Bolus Wizard calculation, JSON text given back as sent, as AAPS restores the
	// record from it
	BolusCalculatorResult *types.JSONTextString `json:"bolusCalculatorResult,omitempty"`
	// EmulatedTreatment is the treatment asked for that this one carries out another way, given back as sent: AAPS's
	// extendedEmulated, the Combo Bolus of an extended bolus it gives by a Temp Basal, which it reads back as that bolus
	EmulatedTreatment *json.RawMessage `json:"extendedEmulated,omitempty"`

	// Exercise
	ActivityType *types.ShortString   `json:"activityType,omitempty"` // Type of activity
	Steps        *types.FlexibleInt64 `json:"steps,omitempty"`        // Step count
	Calories     *types.FlexibleInt64 `json:"calories,omitempty"`     // Calories burned
	HeartRate    *types.FlexibleInt64 `json:"heartRate,omitempty"`    // Heart rate

	// Duration is read from and written as duration and durationInMilliseconds
	Duration     *types.Duration    `json:"-"`
	DurationType *types.ShortString `json:"durationType,omitempty"` // Loop's "indefinite" override

	// Treatment-specific fields
	Profile             *types.ShortString     `json:"profile,omitempty"`
	OriginalProfileName *types.ShortString     `json:"originalProfileName,omitempty"`
	ProfileJSON         *types.LongJSONString  `json:"profileJson,omitempty"`
	Percent             *types.FlexibleFloat64 `json:"percentage,omitempty"`
	Timeshift           *types.FlexibleInt64   `json:"timeshift,omitempty"`
	// The AAPS switch a profile switch, or an effective one (a Note), was made from; its times are in milliseconds
	OriginalCustomizedName *types.ShortString   `json:"originalCustomizedName,omitempty"`
	OriginalTimeshiftMs    *types.FlexibleInt64 `json:"originalTimeshift,omitempty"`
	OriginalPercentage     *types.FlexibleInt64 `json:"originalPercentage,omitempty"`
	OriginalDurationMs     *types.FlexibleInt64 `json:"originalDuration,omitempty"`
	OriginalEnd            *types.FlexibleInt64 `json:"originalEnd,omitempty"`

	// AAPS's running mode, e.g. DISCONNECTED_PUMP, whether the loop forced it and why; how long it was to last, in ms,
	// is OriginalDurationMs above, which a profile switch has too
	Mode       *types.ShortString     `json:"mode,omitempty"`
	AutoForced *bool                  `json:"autoForced,omitempty"`
	Reasons    *types.SanitizedString `json:"reasons,omitempty"`

	Rate     *types.FlexibleFloat64 `json:"rate,omitempty"`
	Absolute *types.FlexibleFloat64 `json:"absolute,omitempty"`
	// TempBasalPercent is a temp basal's change from the basal in percent, as Nightscout has it, so -50 is half of it and
	// -100 a zero temp, where a profile switch's is percentage
	TempBasalPercent *types.FlexibleFloat64 `json:"percent,omitempty"`

	HighTarget              *types.FlexibleFloat64   `json:"targetTop,omitempty"`
	LowTarget               *types.FlexibleFloat64   `json:"targetBottom,omitempty"`
	CorrectionRange         []*types.FlexibleFloat64 `json:"correctionRange,omitempty"` // [low, high]
	InsulinNeedsScaleFactor *types.FlexibleFloat64   `json:"insulinNeedsScaleFactor,omitempty"`

	Units *consts.Units `json:"units,omitempty"`

	SensorCode    *types.ShortString `json:"sensorCode,omitempty"`
	TransmitterID *types.ShortString `json:"transmitterId,omitempty"`

	// PumpID is AAPS's id for a pump's record, which it finds its own by
	PumpID     *types.ClientID    `json:"pumpId,omitempty"`
	PumpSerial *types.ShortString `json:"pumpSerial,omitempty"`
	PumpType   *types.ShortString `json:"pumpType,omitempty"`
	// EndingPumpID is the pump's id of the record that ended it, AAPS's endId, as it sends when the pump ends a temp
	// basal or extended bolus early, given back as sent
	EndingPumpID *types.ClientID `json:"endId,omitempty"`

	Notes     *types.SanitizedString `json:"notes,omitempty"`
	EnteredBy *types.ShortString     `json:"enteredBy,omitempty"`
	Reason    *types.ShortString     `json:"reason,omitempty"`
	// UUID is xDrip+'s id, which it matches its own treatments by
	UUID *types.ClientID `json:"uuid,omitempty"`
	// Loop's id for a carb entry or dose, which it finds its own by, given back as sent; the identifier is made from it
	SyncIdentifier *string `json:"syncIdentifier,omitempty"`
	// Loop's insulin of a dose, a bolus's insulin not absorbed, and when a carb entry was entered, given back as sent
	InsulinType   *types.ShortString     `json:"insulinType,omitempty"`
	Unabsorbed    *types.FlexibleFloat64 `json:"unabsorbed,omitempty"`
	UserEnteredAt *types.DateString      `json:"userEnteredAt,omitempty"`
	// When iAPS's carbs were entered, which it deletes them by, given back as sent
	CreationDate *types.DateString `json:"creation_date,omitempty"`

	// Default String Fields
	Device  *types.ShortString `json:"device,omitempty"`  // Device used for the activity
	App     *types.ShortString `json:"app,omitempty"`     // App used for the activity
	Subject *types.ShortString `json:"subject,omitempty"` // Subject of the activity

	// Date is when it happened, read from and written as its TimeAliases
	Date             *types.DateInt       `json:"-"`
	UtcOffsetMinutes *types.FlexibleInt64 `json:"utcOffset,omitempty"` // Minutes offset from UTC

	// Given back for Loop's NightscoutKit, which drops a bolus without programmed and a temp basal without temp
	Programmed *types.FlexibleFloat64 `json:"programmed,omitempty"`
	Temp       *types.ShortString     `json:"temp,omitempty"`

	// SentJSON is the JSON it was sent as, to tell one sent again with changes from one sent the same
	SentJSON string `json:"-"`
}

// MaxSyncIdentifierLength is the longest syncIdentifier given back, as an Omnipod dose's is 60 to 70 characters
const MaxSyncIdentifierLength = 256

// InsulinConfig is AAPS's insulin, its times in milliseconds
type InsulinConfig struct {
	InsulinLabel    *types.ShortString     `json:"insulinLabel,omitempty"`
	InsulinEndTime  *types.FlexibleInt64   `json:"insulinEndTime,omitempty"`
	InsulinPeakTime *types.FlexibleInt64   `json:"insulinPeakTime,omitempty"`
	Concentration   *types.FlexibleFloat64 `json:"concentration,omitempty"`
}

func (t *Treatment) UnmarshalJSON(data []byte) error {
	date, offset, err := treatmentTimes.Read(data)
	if err != nil {
		return err
	}
	type Alias Treatment
	// We here extract some fields used by other models as a unique identfier
	aux := struct {
		LegacyID *types.IdentifierString `json:"_id"`
		// Trio's own id, which it deletes by; one that is not an identifier is left out rather than refuse the upload
		ID             json.RawMessage `json:"id"`
		SyncIdentifier json.RawMessage `json:"syncIdentifier"`
		// Shadows EventType, to tell one sent as "<none>"
		EventType json.RawMessage `json:"eventType"`
		types.SentDuration
		*Alias
	}{
		Alias: (*Alias)(t),
	}

	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}

	t.SentJSON = string(data)

	if len(aux.EventType) > 0 && string(aux.EventType) != "null" {
		var eventType TreatmentEventType
		if err := json.Unmarshal(aux.EventType, &eventType); err != nil {
			return err
		}
		var sent string
		if json.Unmarshal(aux.EventType, &sent) == nil && strings.EqualFold(strings.TrimSpace(sent), "<none>") {
			eventType = t.noEventType()
			// Juggluco's long-acting insulin has the notes "Long-Acting" (writetreatment in common.cpp), and is basal
			// insulin, as AAPS marks a bolus of it, so followers do not count it as a bolus
			if eventType == CorrectionBolus && t.IsBasalInsulin == nil && t.Notes != nil && *t.Notes == "Long-Acting" {
				t.IsBasalInsulin = new(true)
			}
		}
		t.EventType = &eventType
	}

	// Identitfiers
	if t.Identifier == nil {
		t.Identifier = aux.LegacyID
	}
	if t.Identifier == nil {
		t.Identifier = types.IdentifierFromJSON(aux.ID)
	}
	if t.Identifier == nil {
		t.Identifier = types.IdentifierFromJSON(aux.SyncIdentifier)
	}
	var syncIdentifier string
	if json.Unmarshal(aux.SyncIdentifier, &syncIdentifier) == nil && syncIdentifier != "" && len(syncIdentifier) <= MaxSyncIdentifierLength {
		t.SyncIdentifier = &syncIdentifier
	}
	if t.Identifier == nil && t.UUID != nil {
		t.Identifier = types.ToIdentifierString(string(*t.UUID))
	}

	t.Duration = aux.SentDuration.Duration()

	if t.EventType != nil && (*t.EventType == ComboBolus || t.SplitNow != nil) {
		t.splitCombo()
	}

	t.Date, t.UtcOffsetMinutes = date, offset
	return nil
}

// treatmentTimes are when a treatment happened: eventTime is its created_at, as Nightscout stores a careportal's or
// xDrip4iOS's; a timestamp, a string or ms, is when it was with no other time, and xDrip+'s ms one gives its
// created_at of whole seconds its milliseconds. It is given back on API v1 for Loop's NightscoutKit, which drops a
// treatment without one, in UTC, as LoopFollow reads it before created_at and drops its offset, but not on API v3,
// as AAPS drops a treatment whose timestamp is not a number.
var treatmentTimes = types.TimeAliases{{Name: "date", Millis: true}, {Name: "eventTime", Write: types.WriteNever},
	{Name: "created_at"}, {Name: "timestamp", Write: types.WriteV1}}

// IsSMB is whether it is a loop's small automatic bolus as AAPS, Trio and iAPS send one: AAPS as a bolus of the type
// SMB, and Trio and iAPS as an SMB treatment
func (t Treatment) IsSMB() bool {
	return (t.EventType != nil && *t.EventType == SMB) || (t.Type != nil && IsSMBType(string(*t.Type)))
}

// IsSMBType is whether a dose's type says it is an SMB, in any case, as AAPS sends it and the site's form can save it
func IsSMBType(doseType string) bool {
	return strings.EqualFold(doseType, string(SMB))
}

func (t Treatment) TimeAliases() types.TimeAliases {
	return treatmentTimes
}

// splitCombo is a Combo Bolus's, or a split treatment's, dose given at once, its insulin, and the part given over its
// duration after it, as
// Nightscout's careportal sends all of it as enteredinsulin, the part at once as insulin, and their percents as
// splitNow and splitExt; AAPS sends an extended bolus as enteredinsulin with a splitNow of 0. A split outside 0 to 100
// is not read. Insulin more than enteredinsulin, as a patch merged into the stored treatment sends, is a new dose.
func (t *Treatment) splitCombo() {
	now, ext := t.SplitNow, t.SplitExt
	if now == nil || *now < 0 || *now > 100 || ext != nil && (*ext < 0 || *ext > 100) {
		now, ext = nil, nil
	}
	if ext == nil && now != nil {
		ext = new(100 - *now)
	}
	var extended float64
	switch {
	case t.EnteredInsulin != nil && (t.Insulin == nil || *t.Insulin <= *t.EnteredInsulin):
		if t.Insulin == nil {
			t.Insulin = new(types.FlexibleFloat64(0))
			if now != nil {
				t.Insulin = new(types.FlexibleFloat64(consts.Round(t.EnteredInsulin.Float64()*now.Float64()/100, 5)))
			}
		}
		extended = t.EnteredInsulin.Float64() - t.Insulin.Float64()
	case t.Insulin != nil && now != nil && *now > 0:
		extended = t.Insulin.Float64() * ext.Float64() / now.Float64()
	}
	if extended = consts.Round(extended, 5); extended > 0 {
		t.ExtendedDose = new(types.FlexibleFloat64(extended))
		if t.Duration != nil {
			t.ExtendedDurationMs = new(t.Duration.Milliseconds())
		}
	}
}

// noEventType is the event type of a treatment sent with none, "<none>", as xDrip+ sends every bolus, carbs and note
// and Juggluco its amounts: one with insulin and carbs is a Meal Bolus, one with carbs a Carb Correction and one with
// insulin a Correction Bolus, as LoopFollow and NightscoutKit only read amounts of those, and one with neither a Note
func (t *Treatment) noEventType() TreatmentEventType {
	insulin, carbs := t.Insulin != nil && *t.Insulin > 0, t.Carbs != nil && *t.Carbs > 0
	switch {
	case insulin && carbs:
		return MealBolus
	case carbs:
		return CarbCorrection
	case insulin:
		return CorrectionBolus
	}
	return Note
}

//"eventType": "Correction Bolus",
// "eventType": "Temporary Target",
// "eventType": "Meal Bolus",
// "eventType": "Temp Basal",
// "eventType": "Note",
// "eventType": "Profile Switch",
// "eventType": "Carb Correction",

//////
// Subtypes and Constants
//////

type TreatmentEventType string

const (
	// Records & alerts
	Announcement TreatmentEventType = "Announcement"
	Note         TreatmentEventType = "Note"
	Question     TreatmentEventType = "Question"
	DADAlert     TreatmentEventType = "D.A.D. Alert"

	// Glucose
	BGCheck TreatmentEventType = "BG Check"

	//Carbs
	CarbCorrection TreatmentEventType = "Carb Correction"

	// Boluses
	Bolus           TreatmentEventType = "Bolus"
	BolusWizard     TreatmentEventType = "Bolus Wizard"
	ComboBolus      TreatmentEventType = "Combo Bolus"
	CorrectionBolus TreatmentEventType = "Correction Bolus"
	MealBolus       TreatmentEventType = "Meal Bolus"
	SnackBolus      TreatmentEventType = "Snack Bolus"
	// Trio and iAPS send an automatic bolus as SMB, and insulin not from the pump as External Insulin
	SMB             TreatmentEventType = "SMB"
	ExternalInsulin TreatmentEventType = "External Insulin"

	// Activity
	Exercise TreatmentEventType = "Exercise"

	// Algorithms
	ProfileSwitch   TreatmentEventType = "Profile Switch"
	TempBasal       TreatmentEventType = "Temp Basal"
	TemporaryTarget TreatmentEventType = "Temporary Target"
	// TemporaryOverride is Loop's override, kept as a temp target with its insulin needs scale factor
	TemporaryOverride TreatmentEventType = "Temporary Override"
	// Loop's and Trio's pump suspends and resumes
	SuspendPump TreatmentEventType = "Suspend Pump"
	ResumePump  TreatmentEventType = "Resume Pump"

	// Device Events
	OpenAPSOffline    TreatmentEventType = "OpenAPS Offline"
	PumpBatteryChange TreatmentEventType = "Pump Battery Change"
	SensorChange      TreatmentEventType = "Sensor Change"
	SensorStart       TreatmentEventType = "Sensor Start"
	SensorStop        TreatmentEventType = "Sensor Stop"
	SiteChange        TreatmentEventType = "Site Change"
	InsulinChange     TreatmentEventType = "Insulin Change"
	CannulaFill       TreatmentEventType = "Cannula Fill"
	Prime             TreatmentEventType = "Prime"
	ReservoirChange   TreatmentEventType = "Reservoir Change"
	Calibration       TreatmentEventType = "Calibration"

	//
	Unknown TreatmentEventType = "Unknown"
)

func (t TreatmentEventType) String() string {
	return string(t)
}

func (t *TreatmentEventType) Stringp() *string {
	if t == nil {
		return nil
	}
	s := string(*t)
	return &s
}

func ToSnakeCase(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), "_"))
}

var TreatmentEventTypes = []TreatmentEventType{
	Announcement,
	BGCheck,
	Bolus,
	BolusWizard,
	CarbCorrection,
	ComboBolus,
	CorrectionBolus,
	DADAlert,
	Exercise,
	InsulinChange,
	MealBolus,
	Note,
	OpenAPSOffline,
	ProfileSwitch,
	PumpBatteryChange,
	Question,
	SensorChange,
	SensorStart,
	SensorStop,
	SiteChange,
	SnackBolus,
	SMB,
	ExternalInsulin,
	TempBasal,
	TemporaryTarget,
	TemporaryOverride,
	SuspendPump,
	ResumePump,
	CannulaFill,
	Prime,
	ReservoirChange,
	Calibration,
}

func (t *TreatmentEventType) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}

	// xDrip4iOS sends carbs on their own as "Carbs"
	if strings.TrimSpace(s) == "Carbs" {
		*t = CarbCorrection
		return nil
	}
	// Nightscout's careportal cancels a temp target as a "Temporary Target Cancel" of 0 minutes, which AAPS sends as a
	// temp target of 0 minutes
	if strings.TrimSpace(s) == "Temporary Target Cancel" {
		*t = TemporaryTarget
		return nil
	}
	// Nightscout's careportal starts and ends a temp basal as a "Temp Basal Start" and a "Temp Basal End", with no
	// rate, which Nightscout reads as temp basals as it reads each type with "Temp Basal" in it
	if s := strings.TrimSpace(s); s == "Temp Basal Start" || s == "Temp Basal End" {
		*t = TempBasal
		return nil
	}
	// AAPS names a meter glucose "Mbg" (TE.Type.NS_MBG), but reads no treatment of that type: it reads finger sticks
	// only from BG Checks
	if strings.TrimSpace(s) == "Mbg" {
		*t = BGCheck
		return nil
	}
	for _, et := range TreatmentEventTypes {
		if strings.TrimSpace(s) == string(et) {
			*t = et
			return nil
		}
	}
	// "<none>" is Nightscout's careportal's treatment with no event type, which Juggluco sends its amounts as and xDrip+
	// gives every bolus, carbs and note; a treatment sent so takes its type from its amounts (noEventType), and is
	// otherwise a note
	if strings.EqualFold(strings.TrimSpace(s), "<none>") {
		*t = Note
		return nil
	}
	// AAPS records exporting its settings as a "SettingsExport", which has nothing to dose, so it is a note
	if strings.TrimSpace(s) == "SettingsExport" {
		*t = Note
		return nil
	}
	return fmt.Errorf("unknown treatment event type: %s", s)
}

type GlucoseType string

const (
	Sensor GlucoseType = "Sensor"
	Finger GlucoseType = "Finger"
	Meter  GlucoseType = "Meter"
	// Manual is a finger stick typed in, as AAPS and iAPS send it
	Manual GlucoseType = "Manual"
)

// maxGlucoseTypeLength is the most of a glucose type kept, as its column holds 32 characters
const maxGlucoseTypeLength = 32

func (t *GlucoseType) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}

	// xDrip4iOS adds the reading after a colon, e.g. "Finger: 6.7 mmol/L"
	kind, _, _ := strings.Cut(s, ":")
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "sensor":
		*t = Sensor
	case "finger":
		*t = Finger
	case "meter":
		*t = Meter
	case "manual":
		*t = Manual
	default:
		// Another type is kept as sent, as Nightscout does, rather than refuse the treatment
		if len(s) > maxGlucoseTypeLength {
			s = strings.ToValidUTF8(s[:maxGlucoseTypeLength], "")
		}
		*t = GlucoseType(s)
	}

	return nil
}

// MarshalJSON writes its duration as its fields
func (t Treatment) MarshalJSON() ([]byte, error) {
	return json.Marshal(t.JSONValue())
}

// JSONValue is what MarshalJSON writes, a value with no MarshalJSON of its own, so that it is marshalled with no
// copy of its JSON to check, as a search writes many
func (t Treatment) JSONValue() any {
	type Alias Treatment
	return struct {
		Alias
		types.DurationFields
	}{Alias(t), t.Duration.Fields()}
}

func (t Treatment) GetDevice() *string {
	return t.Device.Stringp()
}

func (t Treatment) GetApp() *string {
	return t.App.Stringp()
}

func (t Treatment) GetSubject() *string {
	return t.Subject.Stringp()
}

// V3 is the treatment as API v3 and its storage socket write it: its duration in whole minutes, as AAPS reads it as a
// whole number (RemoteTreatment.duration) and drops a treatment, or a page of them, whose duration has a fraction. Its
// durationInMilliseconds, which AAPS reads first, is exact; API v1 gives the nearest minutes.
//
// A profile switch's timeshift is in milliseconds too, as AAPS reads it so: one AAPS sent, with its
// originalProfileName, is already, and another, from the site or the careportal, is in hours.
//
// Its protein, fat, preBolus and percentage are whole numbers too: AAPS reads each as an Int, and one with a fraction,
// as the site or a careportal can send, fails the page of treatments it is in, which AAPS then asks for without end.
func (t Treatment) V3() any {
	t.Duration = t.Duration.InWholeMinutes()
	for _, number := range []**types.FlexibleFloat64{&t.Protein, &t.Fat, &t.PreBolus, &t.Percent} {
		if *number != nil {
			*number = new(types.FlexibleFloat64(math.Round(float64(**number))))
		}
	}
	if t.Timeshift != nil && t.OriginalProfileName == nil {
		t.Timeshift = new(*t.Timeshift * 3_600_000)
	}
	return t
}

// MergeAliases are the fields a merge takes out of the stored treatment when one is sent, as they say the same: a
// duration sent is no longer indefinite, its targets are its correction range, and a temp basal's rate is its percent
func (t Treatment) MergeAliases() map[string][]string {
	return map[string][]string{
		"duration":               {"durationInMilliseconds", "durationType"},
		"durationInMilliseconds": {"duration", "durationType"},
		"targetTop":              {"correctionRange"},
		"targetBottom":           {"correctionRange"},
		"correctionRange":        {"targetTop", "targetBottom"},
		"absolute":               {"rate", "percent"},
		"rate":                   {"absolute", "percent"},
		"percent":                {"absolute", "rate"},
	}
}

// GlucoseFields are the fields whose glucose is in the treatment's units
func (t Treatment) GlucoseFields() []string {
	return []string{"glucose", "targetTop", "targetBottom", "correctionRange"}
}

func (t Treatment) GetDate() *int64 {
	return t.Date.Int64p()
}

func (t Treatment) GetUtcOffsetMinutes() *int64 {
	return t.UtcOffsetMinutes.Int64p()
}

func (t Treatment) GetIdentifier() *string {
	return t.Identifier.Stringp()
}
