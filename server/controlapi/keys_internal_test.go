package controlapi

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/server/components/control_templ/control_keys_templ"
)

// The Keys page and its JSON give the first 50 sites that have stored secrets to move, and the page says that there
// are more, whether the control plane has stored secrets, which are a row of the same query, or has none
func TestKeysGivesTheFirst50SitesToMove(t *testing.T) {
	controlDB, err := db.NewControlDB(t.Context(), testConfig)
	require.NoError(t, err)
	defer controlDB.Close()
	// site makes the site an email that the primary generation did not encrypt
	site := func(id string) {
		_, err := controlDB.Queries.CreateSite(t.Context(), controldb.CreateSiteParams{ID: id, BackupKeyHash: "hash"})
		require.NoError(t, err)
		require.NoError(t, controlDB.Queries.UpdateSiteEmail(t.Context(), controldb.UpdateSiteEmailParams{ID: id, EmailEnc: new("not-the-primary")}))
	}
	check := func(why string, toMove int64, more bool) {
		keys, err := keyGenerations(t.Context(), controlDB)
		require.NoError(t, err, why)
		require.Len(t, keys.SitesToMove, int(min(toMove, 50)), why)
		require.Equal(t, []int64{toMove, 0}, []int64{keys.SitesTotal, keys.SitesDone}, why)
		var page bytes.Buffer
		require.NoError(t, control_keys_templ.Keys(keys).Render(t.Context(), &page), why)
		require.Equal(t, int(min(toMove, 50)), strings.Count(page.String(), `id="control--keys--secrets--site--`), why)
		require.Equal(t, more, strings.Contains(page.String(), `id="control--keys--more"`), why)
	}
	for i := range 50 {
		site(fmt.Sprintf("site%04d", i))
	}
	check("50 sites, and the control plane has no stored secret", 50, false)
	site("site0050")
	check("51 sites, and the control plane has no stored secret", 51, true)
	require.NoError(t, controlDB.SeedDevAdmin(t.Context()))
	check("51 sites, and the control plane has a stored secret", 51, true)
	require.NoError(t, controlDB.Queries.UpdateSiteEmail(t.Context(), controldb.UpdateSiteEmailParams{ID: "site0050"}))
	check("50 sites, and the control plane has a stored secret", 50, false)
}
