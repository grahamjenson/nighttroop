package can

// site_stores.go: who may search, get, create, update and delete each store of the site API. The stores are in groups:
// the admin's, each identity's own, the treatments a Caregiver changes, and the summaries a clinician reads. All other
// stores are the site's data.

import (
	"slices"

	"nighttroop.t1d.nz/data/sql/controldb"
)

// Action is what a request does with a store, so an identity's permissions can differ by action
type Action string

const (
	ActionSearch Action = "search"
	ActionGet    Action = "get"
	ActionCreate Action = "create"
	ActionUpdate Action = "update"
	ActionDelete Action = "delete"
)

// The stores of each group of can.yml that has stores
var (
	adminStores, ownStores           = storesOf("admin"), storesOf("own")
	caregiverStores, clinicianStores = storesOf("treatments"), storesOf("summaries")
)

// groupOf is the group of each store that is in one, and otherStores the group of each other store, the site's data
var groupOf, otherStores = func() (map[string]*Group, *Group) {
	of, other := map[string]*Group{}, (*Group)(nil)
	for _, g := range TheRules.Stores {
		for _, store := range g.Stores {
			of[store] = g
		}
		if len(g.Stores) == 0 {
			other = g
		}
	}
	return of, other
}()

// IdentityAccessStore is whether the identity may do the action on the store, by the group of the store in can.yml:
// a search or a get reads, and each other action changes.
// If there is no identity (signed out), the answer is no.
func IdentityAccessStore(identity *controldb.SiteIdentity, store string, action Action) bool {
	if identity == nil {
		return false
	}
	g, ok := groupOf[store]
	if !ok {
		g = otherStores
	}
	if action == ActionSearch || action == ActionGet {
		return slices.Contains(g.Read, string(identity.Role))
	}
	return slices.Contains(g.Change, string(identity.Role))
}
