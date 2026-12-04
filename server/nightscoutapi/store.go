package nightscoutapi

import (
	"context"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/server/nightscoutapi/nscollections"
	"nighttroop.t1d.nz/server/nightscoutapi/nsquery"
	"nighttroop.t1d.nz/server/nightscoutapi/nsutils"

	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/httputils"
)

// See docs/nightscout_api.md#from-a-handler-to-the-site-db
type NightTroopAPIStore struct {
	controlDB *db.ControlDB
	config    *config.ServerConfig

	stores map[nsutils.Collection]nscollections.CollectionStore
}

func NewNightTroopAPIStore(controlDB *db.ControlDB, config *config.ServerConfig) *NightTroopAPIStore {
	return &NightTroopAPIStore{
		controlDB: controlDB,
		config:    config,
		stores:    AllCollections(),
	}
}

func AllCollections() map[nsutils.Collection]nscollections.CollectionStore {
	return map[nsutils.Collection]nscollections.CollectionStore{
		nsutils.Entries:      nscollections.NewEntriesCollection(),
		nsutils.Treatments:   nscollections.NewTreatmentCollection(),
		nsutils.Devicestatus: nscollections.NewDeviceStatusCollection(),
		nsutils.Profile:      nscollections.NewProfileCollection(),
		nsutils.Food:         nscollections.NewFoodCollection(),
		nsutils.Settings:     nscollections.NewSettingsCollection(),
		nsutils.Activity:     nscollections.NewActivityCollection(),
	}
}

func (nts *NightTroopAPIStore) GetStore(collection nsutils.Collection) (nscollections.CollectionStore, bool) {
	collectionsStore, ok := nts.stores[collection]
	return collectionsStore, ok
}

// collectionFor is the collection's store and the request's site, or the error when either is missing
func (nts *NightTroopAPIStore) collectionFor(ctx context.Context, collection nsutils.Collection) (nscollections.CollectionStore, *httputils.SiteContext, *nsutils.HTTPError) {
	collectionsStore, ok := nts.GetStore(collection)
	if !ok {
		return nil, nil, nsutils.ErrInvalidCollection
	}
	siteContext := httputils.GetSiteContext(ctx)
	if siteContext == nil {
		return nil, nil, nsutils.ErrMissingCredentials
	}
	return collectionsStore, siteContext, nil
}

// found is the document, or not found when there is none
func found(doc nsutils.Document, err *nsutils.HTTPError) (nsutils.Document, *nsutils.HTTPError) {
	if err != nil {
		return nil, err
	}
	if doc == nil {
		return nil, nsutils.ErrNotFound
	}
	return doc, nil
}

// foundAnd is found with the flag (created or duplicated) that came with the record
func foundAnd(doc nsutils.Document, flag bool, err *nsutils.HTTPError) (nsutils.Document, bool, *nsutils.HTTPError) {
	r, err := found(doc, err)
	return r, flag && err == nil, err
}

// Create stores the record. It returns the record with its identifier and srvModified, and whether it is a duplicate
// of a record already stored (true) or is new (false).
func (nts *NightTroopAPIStore) Create(ctx context.Context, collection nsutils.Collection, data map[string]any) (nsutils.Document, bool, *nsutils.HTTPError) {
	collectionsStore, siteContext, err := nts.collectionFor(ctx, collection)
	if err != nil {
		return nil, false, err
	}
	return foundAnd(collectionsStore.Create(ctx, siteContext, data))
}

func (nts *NightTroopAPIStore) Get(ctx context.Context, collection nsutils.Collection, identifier string, query nsquery.Query) (nsutils.Document, *nsutils.HTTPError) {
	collectionsStore, siteContext, err := nts.collectionFor(ctx, collection)
	if err != nil {
		return nil, err
	}
	return found(collectionsStore.Get(ctx, siteContext, identifier, query))
}

func (nts *NightTroopAPIStore) Search(ctx context.Context, collection nsutils.Collection, query nsquery.Query) ([]nsutils.Document, *nsutils.HTTPError) {
	collectionsStore, siteContext, err := nts.collectionFor(ctx, collection)
	if err != nil {
		return nil, err
	}
	if query.UnknownFilter {
		return []nsutils.Document{}, nil
	}
	return collectionsStore.Search(ctx, siteContext, query)
}

func (nts *NightTroopAPIStore) History(ctx context.Context, collection nsutils.Collection, since int64, query nsquery.Query) ([]nsutils.Document, *nsutils.HTTPError) {
	collectionsStore, siteContext, err := nts.collectionFor(ctx, collection)
	if err != nil {
		return nil, err
	}
	if query.UnknownFilter {
		return []nsutils.Document{}, nil
	}
	return collectionsStore.History(ctx, siteContext, since, query)
}

func (nts *NightTroopAPIStore) Replace(ctx context.Context, collection nsutils.Collection, identifier string, patch map[string]any, canCreate bool) (nsutils.Document, bool, *nsutils.HTTPError) {
	collectionsStore, siteContext, err := nts.collectionFor(ctx, collection)
	if err != nil {
		return nil, false, err
	}
	return foundAnd(collectionsStore.Replace(ctx, siteContext, identifier, patch, canCreate))
}

func (nts *NightTroopAPIStore) Patch(ctx context.Context, collection nsutils.Collection, identifier string, patch map[string]any) (nsutils.Document, *nsutils.HTTPError) {
	collectionsStore, siteContext, err := nts.collectionFor(ctx, collection)
	if err != nil {
		return nil, err
	}
	return found(collectionsStore.Patch(ctx, siteContext, identifier, patch))
}

func (nts *NightTroopAPIStore) Delete(ctx context.Context, collection nsutils.Collection, identifier string, permanent bool) *nsutils.HTTPError {
	collectionsStore, siteContext, err := nts.collectionFor(ctx, collection)
	if err != nil {
		return err
	}
	return collectionsStore.Delete(ctx, siteContext, identifier, permanent)
}

func (nts *NightTroopAPIStore) DeleteType(ctx context.Context, collection nsutils.Collection, typeString string, permanent bool) (int, *nsutils.HTTPError) {
	collectionsStore, siteContext, err := nts.collectionFor(ctx, collection)
	if err != nil {
		return 0, err
	}
	return collectionsStore.DeleteType(ctx, siteContext, typeString, permanent)
}

func (nts *NightTroopAPIStore) DeleteQuery(ctx context.Context, collection nsutils.Collection, query nsquery.Query) (int, *nsutils.HTTPError) {
	collectionsStore, siteContext, err := nts.collectionFor(ctx, collection)
	if err != nil {
		return 0, err
	}
	return collectionsStore.DeleteQuery(ctx, siteContext, query)
}
