package control_sites_templ

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/models/controlmodels"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/httputils"
)

// TestSiteActionsPackage checks the Package button, in the dangerous actions, shows for a site whose DB is here,
// whatever its size, and not for an archived one
func TestSiteActionsPackage(t *testing.T) {
	size := func(kb int64) *int64 { return &kb }
	for _, test := range []struct {
		name   string
		state  string
		sizeKB *int64
		shown  bool
	}{
		{"over its limit", "live", size(4000), true},
		{"within its limit", "live", size(1000), true},
		{"disabled", "disabled", size(1000), true},
		{"archived", "archived", nil, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			var buf bytes.Buffer
			site := &controlmodels.Site{ID: "site", State: test.state, EstimatedDbSizeKb: test.sizeKB, MaxDbSizeKb: 3000}
			admin := httputils.SetAdminControlContext(httputils.CreateControlContext(context.Background(), nil, "", 0),
				&controldb.ControlIdentity{Role: consts.ControlRoleAdmin}, config.ServerStatus{})
			require.NoError(t, dangerousActions(site).Render(admin, &buf))
			require.Equal(t, test.shown, bytes.Contains(buf.Bytes(), []byte(`id="control--site--package"`)), buf.String())
		})
	}
}

// A site's control settings are shown to every control identity, each with whether it is the server's default or set
// for the site. Only an admin has the form that changes them: a read only identity has no box and no button.
func TestControlSettingsAreSetByAdminsOnly(t *testing.T) {
	site := &controlmodels.Site{ID: "site", State: "live", ControlSettings: controldb.ControlSettings{RetentionHotDays: new(7)}, MaxDbSizeKb: controldb.DefaultMaxDBSizeKB}
	for role, form := range map[consts.ControlRole]bool{consts.ControlRoleAdmin: true, consts.ControlRoleRead: false} {
		var buf bytes.Buffer
		ctx := httputils.SetAdminControlContext(httputils.CreateControlContext(context.Background(), nil, "", 0), &controldb.ControlIdentity{Role: role}, config.ServerStatus{})
		require.NoError(t, controlSettings(site).Render(ctx, &buf))
		page := buf.String()
		require.Contains(t, page, `id="control--site--hot-days--set"`, role)
		require.Contains(t, page, `id="control--site--max-db-size--default"`, role)
		require.Contains(t, page, "7 days", role)
		require.Contains(t, page, "20.0 MB", role)
		require.Contains(t, page, `id="control--site--workflow-records--default"`, role)
		require.Contains(t, page, "10,000 records", role)
		for _, part := range []string{`hx-post="/sites/site/control-settings/confirm"`, `id="control--site--hot-days--input"`, `id="control--site--max-db-size--input"`,
			`id="control--site--workflow-records--input"`,
			`id="control--site--hot-days--clear"`, `id="control--site--control-settings--save"`} {
			require.Equal(t, form, bytes.Contains(buf.Bytes(), []byte(part)), "%s: %s", role, part)
		}
		require.NotContains(t, page, `id="control--site--max-db-size--clear"`, "a setting not set has nothing to clear")
	}
}

// A site's DB size, kept in KB, is shown in MB
func TestSizeMB(t *testing.T) {
	size := func(kb int64) *int64 { return &kb }
	for _, test := range []struct {
		kb   *int64
		want string
	}{
		{nil, "-"},
		{size(0), "0.00"},
		{size(40), "0.04"},
		{size(1024), "1.00"},
		{size(3000), "2.93"},
		{size(512000), "500.00"},
	} {
		require.Equal(t, test.want, sizeMB(test.kb))
	}
}

// A site's identities are counted as people, admins and users, and devices
func TestIdentityTypes(t *testing.T) {
	identities := func(roles ...consts.IdentityRole) []*controlmodels.SiteIdentity {
		list := []*controlmodels.SiteIdentity{}
		for _, role := range roles {
			list = append(list, &controlmodels.SiteIdentity{Role: role})
		}
		return list
	}
	require.Equal(t, "1 person, 2 devices", identityTypes(context.Background(), identities(consts.IdentityRoleAdmin, consts.IdentityRoleDeviceRead, consts.IdentityRoleDevicePWDPhone)))
	require.Equal(t, "2 people, 1 device", identityTypes(context.Background(), identities(consts.IdentityRoleAdmin, consts.IdentityRoleUser, consts.IdentityRoleDeviceRead)))
	require.Equal(t, "0 people, 0 devices", identityTypes(context.Background(), nil))
}
