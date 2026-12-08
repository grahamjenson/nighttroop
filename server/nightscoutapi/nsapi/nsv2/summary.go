package nsv2

import (
	"net/http"

	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/server/nightscoutapi/nsutils"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/httputils"
)

// PropertiesList lists properties using the Nightscout v1 query format.
func Summary(w http.ResponseWriter, r *http.Request, identity *nsutils.Identity) {
	siteContext := httputils.GetSiteContext(r.Context())

	dr := LastDeviceStatusFromPWD(siteContext.SiteDB.Queries(), r.Context())

	last := LastOfTypes(siteContext.SiteDB.Queries(), r.Context(), "Insulin Change", "Sensor Change")
	summary := SummaryStr{
		IOB:           GetIOBFloat(dr),
		COB:           GetCOBFloat(dr),
		CannulaChange: occurredAt(last["Insulin Change"]),
		SensorChange:  occurredAt(last["Sensor Change"]),
	}

	apiutils.WriteJSON(w, http.StatusOK, summary)
}

type SummaryStr struct {
	Current       *SummaryGlucose   `json:"current"`
	History       []*SummaryGlucose `json:"history"`
	IOB           *float64          `json:"iob"`
	COB           *float64          `json:"cob"`
	SensorChange  *int64            `json:"sensor_change"`
	CannulaChange *int64            `json:"cannula_change"`
	Predictions   *Predictions      `json:"predictions"`
	Alarm         *Alarm            `json:"alarm"`
	ServerMills   *int64            `json:"serverMills"`
}

type SummaryGlucose struct {
	SGV       float64 `json:"sgv"`
	Direction string  `json:"direction"`
	TrendRate float64 `json:"trendRate,omitempty"`
	Delta     float64 `json:"delta,omitempty"`
	Mills     int64   `json:"mills"`
	Noise     int64   `json:"noise,omitempty"`
}

type Predictions struct {
	Values        []float64 `json:"values"`
	StartMills    int64     `json:"startMills"`
	IntervalMills int64     `json:"intervalMills"`
	Source        string    `json:"source"`
}

type Alarm struct {
	Level               int    `json:"level"`
	Type                string `json:"type"`
	Message             string `json:"message"`
	TriggeredMills      int64  `json:"triggeredMills"`
	IsSilenced          bool   `json:"isSilenced"`
	SilenceExpiresMills *int64 `json:"silenceExpiresMills"`
}

func GetIOBFloat(dr *sitedb.DeviceReport) *float64 {
	if dr == nil || dr.LoopIob == nil {
		return nil
	}
	return dr.LoopIob
}

func GetCOBFloat(dr *sitedb.DeviceReport) *float64 {
	if dr == nil || dr.LoopCob == nil {
		return nil
	}
	return dr.LoopCob
}

// occurredAt is when the change was, nil without one
func occurredAt(change *sitedb.EventGroup) *int64 {
	if change == nil || change.OccurredAt == 0 {
		return nil
	}
	return &change.OccurredAt
}
