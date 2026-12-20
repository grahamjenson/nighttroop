package nightscoutmodels

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"

	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/types"
)

////
// Each model needs to be able to
// 1. Unmarshal from JSON
// 2. Unmarshal from a Map
// 3. From DB Model
// 4. To Map
// 5. To DB Model
////
// Models
////

type Entry struct {
	// The fields are declared in the order of their JSON names, which is the order the API writes them in (AppendJSON)
	App        *types.ShortString      `json:"app,omitempty"`    // App used for the activity
	Delta      *types.FlexibleFloat64  `json:"delta,omitempty"`  // mg/dL since the reading before, as sent
	Device     *types.ShortString      `json:"device,omitempty"` // Device used for the activity
	Direction  *string                 `json:"direction,omitempty"`
	Filtered   *types.FlexibleFloat64  `json:"filtered,omitempty"`
	Identifier *types.IdentifierString `json:"identifier,omitempty"`
	// AAPS's calibration is an mbg with isCalibration, and the sensor's reading then in mg/dL
	IsCalibration       *bool                  `json:"isCalibration,omitempty"`
	MBG                 *types.FlexibleFloat64 `json:"mbg,omitempty"`
	Noise               *types.FlexibleFloat64 `json:"noise,omitempty"`
	RSSI                *types.FlexibleFloat64 `json:"rssi,omitempty"`
	SensorMgdlAtPairing *types.FlexibleFloat64 `json:"sensorMgdlAtPairing,omitempty"`
	SGV                 *types.FlexibleFloat64 `json:"sgv,omitempty"`
	Subject             *types.ShortString     `json:"subject,omitempty"` // Subject of the activity
	Trend               *types.FlexibleFloat64 `json:"trend,omitempty"`
	Type                *EntryType             `json:"type,omitempty"`
	Unfiltered          *types.FlexibleFloat64 `json:"unfiltered,omitempty"`
	Units               *consts.Units          `json:"units,omitempty"`
	UtcOffsetMinutes    *types.FlexibleInt64   `json:"utcOffset,omitempty"`

	// Date is when it was, read from and written as its TimeAliases
	Date *types.DateInt `json:"-"`
	// Non-JSON values to make mapping easier
	Mgdl *types.FlexibleFloat64 `json:"-"`
}

func (t *Entry) UnmarshalJSON(data []byte) error {
	date, offset, err := entryTimes.Read(data)
	if err != nil {
		return err
	}
	type Alias Entry
	aux := struct {
		ID *types.IdentifierString `json:"_id"`
		// Trio's own id, which it deletes by
		TrioID json.RawMessage `json:"id"`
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
	if t.Identifier == nil {
		t.Identifier = types.IdentifierFromJSON(aux.TrioID)
	}

	// Setting the value, only when sgv or mbg is given so a patch without them leaves it as it is
	if t.Mgdl == nil {
		value := t.SGV
		if value == nil {
			value = t.MBG
		}

		if value != nil {
			res := types.FlexibleFloat64(cmp.Or(t.Units, t.DefaultGlucoseUnits()).ToMGDL(value.Float64()))
			t.Mgdl = &res
		}
	}

	t.Direction = EntryDirection(t.Direction)
	// A trend sent without a direction gives it, as a client may send only Nightscout's trend number, 0 to 9
	if t.Direction == nil && t.Trend != nil && t.Trend.Float64() == math.Trunc(t.Trend.Float64()) && t.Trend.Float64() < nightscoutTrends {
		t.Direction = TrendDirection(new(int64(t.Trend.Float64())))
	}
	t.Noise = WholeNoise((*float64)(t.Noise))

	t.Date, t.UtcOffsetMinutes = date, offset
	return nil
}

// entryTimes are when a reading was: a date sent is kept, with its milliseconds, which Loop's dateString does not
// have, and xDrip4iOS's sysTime is read but not given back
var entryTimes = types.TimeAliases{{Name: "date", Millis: true}, {Name: "dateString"}, {Name: "mills", Millis: true},
	{Name: "sysTime", Write: types.WriteNever}}

func (t Entry) TimeAliases() types.TimeAliases {
	return entryTimes
}

// directions are Nightscout's directions, by their names in any case and by their arrows, as Trio reads a fetch of
// readings as one list and gets none if one has a direction it does not know
var directions = map[string]string{}

func init() {
	for name, arrows := range map[string][]string{
		"TripleUp": {"⤊", "↑↑↑"}, "DoubleUp": {"⇈", "↑↑"}, "SingleUp": {"↑"}, "FortyFiveUp": {"↗"},
		"Flat": {"→", "↔"}, "FortyFiveDown": {"↘"}, "SingleDown": {"↓"}, "DoubleDown": {"⇊", "↓↓"},
		"TripleDown": {"⤋", "↓↓↓"}, "NONE": {"⇼"}, "NOT COMPUTABLE": {"-"}, "RATE OUT OF RANGE": {"⇕"},
	} {
		directions[strings.ToLower(name)] = name
		for _, arrow := range arrows {
			directions[arrow] = name
		}
	}
}

// EntryDirection is a reading's direction as Nightscout names it, NOT COMPUTABLE for one it does not know, and none
// for none
func EntryDirection(direction *string) *string {
	if direction == nil || strings.TrimSpace(*direction) == "" {
		return nil
	}
	if name, ok := directions[strings.ToLower(strings.TrimSpace(*direction))]; ok {
		return &name
	}
	return new("NOT COMPUTABLE")
}

// trends are the directions by their trend number: Nightscout's 0 to 9, then TripleUp and TripleDown, which Nighttroop
// accepts and Nightscout has no number for
var trends = []string{"NONE", "DoubleUp", "SingleUp", "FortyFiveUp", "Flat", "FortyFiveDown", "SingleDown",
	"DoubleDown", "NOT COMPUTABLE", "RATE OUT OF RANGE", "TripleUp", "TripleDown"}

// nightscoutTrends are how many trend numbers Nightscout has
const nightscoutTrends = 10

// DirectionTrend is a direction's trend number, as EntryDirection names it, and none for none
func DirectionTrend(direction *string) *int64 {
	if name := EntryDirection(direction); name != nil {
		return new(int64(slices.Index(trends, *name)))
	}
	return nil
}

// TrendDirection is a trend number's direction, and none for none or a number without one
func TrendDirection(trend *int64) *string {
	if trend == nil || *trend < 0 || *trend >= int64(len(trends)) {
		return nil
	}
	return new(trends[*trend])
}

// EntryTrend is a trend number as an entry gives it back, Nightscout's 0 to 9, and none for TripleUp and TripleDown, as
// Trio reads it as Nightscout's
func EntryTrend(trend *int64) *types.FlexibleFloat64 {
	if trend == nil || *trend >= nightscoutTrends {
		return nil
	}
	return new(types.FlexibleFloat64(*trend))
}

// MergeAliases are the fields a merge takes out of the stored entry when one is sent: the direction and the trend say
// the same, and a direction sent wins over a trend
func (t Entry) MergeAliases() map[string][]string {
	return map[string][]string{"direction": {"trend"}, "trend": {"direction"}}
}

// WholeNoise is a CGM's noise as the whole number Nightscout's apps read, as Trio refuses a fraction
func WholeNoise(noise *float64) *types.FlexibleFloat64 {
	if noise == nil {
		return nil
	}
	return new(types.FlexibleFloat64(math.Round(*noise)))
}

//////
// Subtypes and Constants
//////

type EntryType string

const (
	SGVType EntryType = "sgv"
	MBGType EntryType = "mbg"
)

func (t *EntryType) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}

	switch strings.ToLower(strings.TrimSpace(s)) {
	case "sgv":
		*t = SGVType
	case "mbg":
		*t = MBGType
	default:
		return fmt.Errorf("unknown entry type: %s", s)
	}

	return nil
}

func (t *EntryType) String() string {
	if t == nil {
		return ""
	}
	return string(*t)
}

func (t Entry) GetDevice() *string {
	return t.Device.Stringp()
}

func (t Entry) GetApp() *string {
	return t.App.Stringp()
}

func (t Entry) GetSubject() *string {
	return t.Subject.Stringp()
}

func (t Entry) GetDate() *int64 {
	return t.Date.Int64p()
}

func (t Entry) GetUtcOffsetMinutes() *int64 {
	return t.UtcOffsetMinutes.Int64p()
}

// GiveUtcOffset gives an entry sent with no offset one, as decoding it again with the offset would
func (t *Entry) GiveUtcOffset(minutes int64) {
	t.UtcOffsetMinutes = new(types.FlexibleInt64(minutes))
}

func (t Entry) GetIdentifier() *string {
	return t.Identifier.Stringp()
}

// GlucoseFields are the fields whose glucose is in the entry's units
func (t Entry) GlucoseFields() []string {
	return []string{"sgv", "mbg"}
}

// DefaultGlucoseUnits are the units of glucose sent without units, mg/dL as Nightscout's entries are, never guessed
func (t Entry) DefaultGlucoseUnits() *consts.Units {
	return new(consts.UnitsMGDL)
}
