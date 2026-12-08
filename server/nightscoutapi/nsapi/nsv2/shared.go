package nsv2

import (
	"context"
	"encoding/json"

	"nighttroop.t1d.nz/data/sql/sitedb"
)

func LastDeviceStatusFromPWD(q *sitedb.Queries, ctx context.Context) *sitedb.DeviceReport {
	// We are going to ignore the error here, because not important
	ret, err := q.GetLatestDeviceReportWithPWDInformation(ctx)
	if err != nil {
		ret = nil
	}
	return ret
}

// LastBatteryStatus is the newest device status with the uploader's battery in the last 30 minutes, from any
// device, nil when there is none
func LastBatteryStatus(q *sitedb.Queries, ctx context.Context) *sitedb.DeviceReport {
	ret, err := q.GetLatestDeviceReportWithBattery(ctx)
	if err != nil {
		return nil
	}
	return ret
}

// LastOfTypes are the newest treatment not deleted of each of the types, like a Sensor Change, by its type, read in
// one query. A type with none has no treatment, and no types are no query.
func LastOfTypes(q *sitedb.Queries, ctx context.Context, groupTypes ...string) map[string]*sitedb.EventGroup {
	last := map[string]*sitedb.EventGroup{}
	var groups []*sitedb.EventGroup
	switch len(groupTypes) {
	case 0:
	case 1: // one type is read faster with no list
		groups, _ = q.GetEventGroupOfTypeWithoutJoins(ctx, sitedb.GetEventGroupOfTypeWithoutJoinsParams{GroupType: groupTypes[0], Limit: 1})
	default:
		list, _ := json.Marshal(groupTypes)
		groups, _ = q.NewestEventGroupOfEachType(ctx, sitedb.NewestEventGroupOfEachTypeParams{GroupTypes: new(string(list))})
	}
	for _, group := range groups {
		last[group.GroupType] = group
	}
	return last
}
