package check_alarms

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/settings"
)

// The push of an alarm says its glucose in the units of the people who read it. A device added for a client that
// must have mg/dL (T1D Carer) has mg/dL as its own units, which no person chose, so its pushes are in the site's
// units: mmol/L in a household of mmol/L. An identity with no such client, a person or a device added as Other, keeps
// the units it has of its own. The start, the repeat and the clear of an alarm are said in the same units.
func TestAnAlarmPushSaysGlucoseInTheUnitsOfItsPeople(t *testing.T) {
	mgdl, mmol := consts.UnitsMGDL, consts.UnitsMMOLL
	inMmol, inMgdl := [2]string{"Glucose 2.2 mmol/L.", "Glucose 6.1 mmol/L."}, [2]string{"Glucose 40 mg/dL.", "Glucose 110 mg/dL."}
	tests := []struct {
		name   string
		site   *consts.Units
		role   consts.IdentityRole
		client *string
		own    *consts.Units
		want   [2]string
	}{
		{"a T1D Carer device of a mmol/L site", &mmol, consts.IdentityRoleDeviceReadWrite, new("t1dcarer"), &mgdl, inMmol},
		{"a T1D Carer device of a site with the default units", nil, consts.IdentityRoleDeviceReadWrite, new("t1dcarer"), &mgdl, inMmol},
		{"a T1D Carer device of a mg/dL site", &mgdl, consts.IdentityRoleDeviceReadWrite, new("t1dcarer"), &mgdl, inMgdl},
		{"an xDrip+ device of a mmol/L site", &mmol, consts.IdentityRoleDevicePWDPhone, new("xdrip"), &mgdl, inMmol},
		{"a person who chose mg/dL on a mmol/L site", &mmol, consts.IdentityRoleUser, nil, &mgdl, inMgdl},
		{"a person who chose mmol/L on a mg/dL site", &mgdl, consts.IdentityRoleUser, nil, &mmol, inMmol},
		{"a person with no units of their own on a mg/dL site", &mgdl, consts.IdentityRoleUser, nil, nil, inMgdl},
		{"a device added as Other with mg/dL of its own on a mmol/L site", &mmol, consts.IdentityRoleDeviceRead, new("other"), &mgdl, inMgdl},
		{"a device added as Other on a mmol/L site", &mmol, consts.IdentityRoleDeviceRead, new("other"), nil, inMmol},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			apple := newFakeApple(t)
			r := newRig(t)
			r.credential()
			ctx := t.Context()
			require.NoError(t, r.control.UpdateSiteSettings(ctx, controldb.UpdateSiteSettingsParams{ID: r.site, SettingsJson: settings.StoredOf(settings.Settings{Units: test.site})}))
			_, err := r.checker.controlDB.CreateSiteIdentity(ctx, r.control, r.site, "pushed", test.role, test.client)
			require.NoError(t, err)
			identity, err := r.control.GetSiteIdentity(ctx, controldb.GetSiteIdentityParams{SiteID: r.site, Name: "pushed"})
			require.NoError(t, err)
			r.alarmsOn(identity.ID, settings.Settings{Units: test.own, Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)}}})
			r.register(identity.ID, carerToken)

			r.reading(40)
			r.check(false)
			r.now = r.now.Add(5 * time.Minute)
			r.check(true)
			r.now = r.now.Add(time.Minute)
			r.reading(110)
			r.check(false)
			var bodies []string
			for _, sent := range apple.sent() {
				bodies = append(bodies, sent.Body)
			}
			require.Equal(t, []string{
				test.want[0] + " The alarm started on " + r.site + ".",
				test.want[0] + " The alarm is still active on " + r.site + ".",
				test.want[1] + " The alarm cleared on " + r.site + ".",
			}, bodies)
		})
	}
}
