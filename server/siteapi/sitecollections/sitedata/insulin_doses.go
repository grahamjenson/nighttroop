package sitedata

import (
	"context"

	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/i18n"

	"github.com/a-h/templ"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/models/nightscoutmodels"
	"nighttroop.t1d.nz/models/sitemodels"
	"nighttroop.t1d.nz/server/components/site_templ/site_data_templ"
	"nighttroop.t1d.nz/server/siteapi/siteapiutils"
	"nighttroop.t1d.nz/utils/httputils"
)

type InsulinDosesCollection struct{}

// ////
// Shared
// ////
func (s *InsulinDosesCollection) GetName() string {
	return "insulin_doses"
}

// GetRoute is where the collection is in its URL
func (s *InsulinDosesCollection) GetRoute() string {
	return "insulin"
}

// ////
// CREATE
// ////
func (s *InsulinDosesCollection) CreateRow(ctx context.Context, collectionTx *siteapiutils.CollectionTx, id *string, siteContext *httputils.SiteContext, model *sitemodels.SiteInsulinDose) (*sitedb.InsulinDose, error) {
	// A dose of 0 is none, unless all of it is extended; an update of 0 is one not sent, which keeps its dose
	if model.Dose == 0 && (model.ExtendedDose == nil || *model.ExtendedDose == 0) {
		return nil, apiutils.ErrConstraintCheckFailedWithHint(i18n.NewError("errors.data.dose"))
	}
	params := sitemodels.InsulinDoseToCreate(model, siteContext)
	if model.DoseType != nil && nightscoutmodels.IsSMBType(*model.DoseType) {
		params.Automatic = new(true)
	}
	return siteapiutils.SiteQuery(ctx, collectionTx, (*sitedb.Queries).CreateInsulinDose, params)
}

// NewHTMXResponse is the modal to add an insulin dose in
func (s *InsulinDosesCollection) NewHTMXResponse() templ.Component {
	return site_data_templ.InsulinDoseNew()
}

func (s *InsulinDosesCollection) CreateHTMXResponse(model *sitemodels.SiteInsulinDose) templ.Component {
	return site_data_templ.InsulinDoseCreated(model)
}

// ////
// UPDATE
// ////

// UpdateRow changes a dose's units, type, notes or reason; anything not sent stays as it is. A dose given the type SMB
// is automatic, as one created with it is.
func (s *InsulinDosesCollection) UpdateRow(ctx context.Context, collectionTx *siteapiutils.CollectionTx, siteContext *httputils.SiteContext, oldModel *sitemodels.SiteInsulinDose, model *sitemodels.SiteInsulinDose) (*sitedb.InsulinDose, error) {
	model.ID = oldModel.ID
	params := sitemodels.InsulinDoseToUpdate(model, siteContext)
	if model.DoseType != nil && nightscoutmodels.IsSMBType(*model.DoseType) {
		params.Automatic = new(true)
	}
	return siteapiutils.SiteQuery(ctx, collectionTx, (*sitedb.Queries).UpdateInsulinDose, params)
}

func (s *InsulinDosesCollection) UpdateHTMXResponse(model *sitemodels.SiteInsulinDose) templ.Component {
	return site_data_templ.InsulinDoseUpdated(model)
}

// ////
// Get Model
// /////
func (s *InsulinDosesCollection) GetRow(ctx context.Context, collectionTx *siteapiutils.CollectionTx, id string, siteContext *httputils.SiteContext) (*sitedb.InsulinDose, error) {
	return siteapiutils.SiteQuery(ctx, collectionTx, (*sitedb.Queries).GetInsulinDose, sitedb.GetInsulinDoseParams{ID: id})
}

// ToModel is the site model of a row
func (s *InsulinDosesCollection) ToModel(row *sitedb.InsulinDose, siteContext *httputils.SiteContext) *sitemodels.SiteInsulinDose {
	return sitemodels.InsulinDoseFromDB(row)
}

// GetHTMXResponse is the insulin dose's details, shown in a modal
func (s *InsulinDosesCollection) GetHTMXResponse(model *sitemodels.SiteInsulinDose) templ.Component {
	return site_data_templ.InsulinDoseModal(model)
}

// ///
// Search Models
// ///

func (s *InsulinDosesCollection) SearchRows(ctx context.Context, collectionTx *siteapiutils.CollectionTx, query *apiutils.Query, siteContext *httputils.SiteContext) ([]*sitedb.InsulinDose, error) {
	return siteapiutils.SiteQuery(ctx, collectionTx, (*sitedb.Queries).AllInsulinDoses, siteapiutils.QueryToAllInsulinDoses(query))
}

// SearchTotals are how many the search pages through, and when the earliest and latest occurred
func (s *InsulinDosesCollection) SearchTotals(ctx context.Context, collectionTx *siteapiutils.CollectionTx, query *apiutils.Query, siteContext *httputils.SiteContext) (*apiutils.Totals, error) {
	return siteapiutils.SearchTotals(ctx, collectionTx, (*sitedb.Queries).InsulinDoseTotals)
}

func (s *InsulinDosesCollection) SearchHTMXResponse(models []*sitemodels.SiteInsulinDose, query *apiutils.Query) templ.Component {
	return site_data_templ.InsulinDosesTable(models, query.Skip, query.Limit, query.Before)
}

// ///
// Delete
// ///

// DeleteRow soft deletes, like the Nightscout API, so syncing clients see the delete
func (s *InsulinDosesCollection) DeleteRow(ctx context.Context, collectionTx *siteapiutils.CollectionTx, id string, siteContext *httputils.SiteContext) error {
	return siteapiutils.SoftDelete(ctx, collectionTx, id, siteContext, (*sitedb.Queries).SoftDeleteInsulinDose)
}

func (s *InsulinDosesCollection) DeleteHTMXResponse(model *sitemodels.SiteInsulinDose) templ.Component {
	return site_data_templ.InsulinDoseDeleted()
}
