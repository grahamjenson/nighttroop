package testutils

import (
	"testing"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/utils/alarms"
)

// FillSnoozes snoozes count alarms of a site from at, in ms, by reason, for the identities 100 to 104 in turn, so a
// site's most of a day leaves each under its own share. Each snooze is of up to 8 alarms, as the caps of SnoozeAlarms
// count the alarms snoozed and each snooze reads every one before it: a snooze for each alarm takes 10 seconds or more.
func FillSnoozes(t testing.TB, controlDB *db.ControlDB, siteID string, count, at int64, reason alarms.Reason) {
	t.Helper()
	for i := int64(0); count > 0; i++ {
		types := alarms.Types[:min(count, 8)]
		if err := controlDB.SnoozeAlarms(t.Context(), siteID, 100+i%5, types, at+i, at+i+1, reason, false); err != nil {
			t.Fatalf("cannot snooze %d alarms with %d left: %v", len(types), count, err)
		}
		count -= int64(len(types))
	}
}
