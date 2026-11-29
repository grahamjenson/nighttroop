package sitesettings

import (
	"context"
	"strconv"

	"github.com/a-h/templ"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/models/sitemodels"
	"nighttroop.t1d.nz/server/components/site_templ/site_settings_templ"
	"nighttroop.t1d.nz/server/siteapi/siteapiutils"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/i18n"
	"nighttroop.t1d.nz/utils/push"
	"nighttroop.t1d.nz/utils/security"
)

// maxPushCredentials is the most push credentials a site can have, far more than a family's own builds of apps need
const maxPushCredentials = 5

// PushCredentialsCollection is the site admin's credentials for pushes to apps they build themselves, such as Loop,
// which only the site's identities use. Its secret is encrypted and never returned; to change one, delete it and add
// it again.
type PushCredentialsCollection struct{}

// ////
// Shared
// ////
func (s *PushCredentialsCollection) GetName() string {
	return "push_credentials"
}

// GetRoute is where the collection is in its URL
func (s *PushCredentialsCollection) GetRoute() string {
	return "push-credentials"
}

// ToModel is the credential: it is converted as it is read, so its row is its model
func (s *PushCredentialsCollection) ToModel(row *sitemodels.PushCredential, _ *httputils.SiteContext) *sitemodels.PushCredential {
	return row
}

// ////
// CREATE
// ////

// CreateRow checks the credential and keeps it, its secret encrypted, for the site the request is for
func (s *PushCredentialsCollection) CreateRow(ctx context.Context, collectionTx *siteapiutils.CollectionTx, id *string, siteContext *httputils.SiteContext, model *sitemodels.PushCredential) (*sitemodels.PushCredential, error) {
	q, err := collectionTx.Control()
	if err != nil {
		return nil, err
	}
	return CreatePushCredential(ctx, q, siteContext.Config.Security, model, sitemodels.PushCredentialToCreate(model, siteContext))
}

// CreatePushCredential checks the credential and keeps it as params, its secret encrypted, within its site's limit,
// counted with q, so in a transaction two creates at once cannot both pass it. The control site adds them with it too.
func CreatePushCredential(ctx context.Context, q *controldb.Queries, sec *security.SecurityConfig, model *sitemodels.PushCredential, params controldb.CreatePushCredentialParams) (*sitemodels.PushCredential, error) {
	if model.Name == "" || len(model.Name) > 64 || model.Secret == nil {
		return nil, apiutils.ErrMissingRequiredFieldWithHint("errors.missing_field.push_credential")
	}
	if err := push.Check(push.Credential{Provider: model.Provider, TeamOrProjectID: model.TeamOrProjectID, KeyID: model.KeyID,
		Secret: *model.Secret, Apps: model.Apps, BundleIDs: model.BundleIDs}); err != nil {
		return nil, apiutils.ErrBadBodyWithHint(err)
	}
	// A credential for every site, with no site of its own, is encrypted for none
	credentialSite := ""
	if params.SiteID != nil {
		credentialSite = *params.SiteID
	}
	secretEnc, err := sec.EncryptFor(security.PurposePushSecret, credentialSite, *model.Secret)
	if err != nil {
		return nil, err
	}
	count, err := q.CountPushCredentials(ctx, controldb.CountPushCredentialsParams{SiteID: params.SiteID})
	if err != nil {
		return nil, err
	}
	if count >= maxPushCredentials {
		return nil, apiutils.ErrConstraintCheckFailedWithHint(i18n.NewError("errors.site.max_push_credentials", i18n.Data{"Max": maxPushCredentials}))
	}
	params.SecretEnc = &secretEnc
	credential, err := q.CreatePushCredential(ctx, params)
	if err != nil {
		return nil, err
	}
	return sitemodels.PushCredentialFromDB(credential), nil
}

// NewHTMXResponse is the modal to add a credential in
func (s *PushCredentialsCollection) NewHTMXResponse() templ.Component {
	return site_settings_templ.PushCredentialNew()
}

func (s *PushCredentialsCollection) CreateHTMXResponse(model *sitemodels.PushCredential) templ.Component {
	return site_settings_templ.PushCredentialRow(model)
}

// ////
// Get Model
// /////
func (s *PushCredentialsCollection) GetRow(ctx context.Context, collectionTx *siteapiutils.CollectionTx, id string, siteContext *httputils.SiteContext) (*sitemodels.PushCredential, error) {
	credentialID, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return nil, apiutils.ErrNotFound
	}
	credential, err := siteapiutils.ControlQuery(ctx, collectionTx, (*controldb.Queries).GetPushCredential, controldb.GetPushCredentialParams{ID: credentialID, SiteID: &siteContext.SiteID})
	if err != nil {
		return nil, err
	}
	return sitemodels.PushCredentialFromDB(credential), nil
}

func (s *PushCredentialsCollection) GetHTMXResponse(model *sitemodels.PushCredential) templ.Component {
	return site_settings_templ.PushCredentialRow(model)
}

// ///
// Search Models
// ///

// SearchRows is the site's credentials, newest first
func (s *PushCredentialsCollection) SearchRows(ctx context.Context, collectionTx *siteapiutils.CollectionTx, query *apiutils.Query, siteContext *httputils.SiteContext) ([]*sitemodels.PushCredential, error) {
	credentials, err := siteapiutils.ControlQuery(ctx, collectionTx, (*controldb.Queries).SearchPushCredentials, controldb.SearchPushCredentialsParams{SiteID: &siteContext.SiteID,
		Skip: query.Skip, Limit: query.Limit})
	if err != nil {
		return nil, err
	}
	models := make([]*sitemodels.PushCredential, 0, len(credentials))
	for _, credential := range credentials {
		models = append(models, sitemodels.PushCredentialFromDB(credential))
	}
	return models, nil
}

func (s *PushCredentialsCollection) SearchHTMXResponse(models []*sitemodels.PushCredential, query *apiutils.Query) templ.Component {
	return site_settings_templ.PushCredentialsTable(models)
}

// ///
// Delete
// ///

// DeleteRow deletes the credential for good, with its secret and the tokens kept for it, so pushes no longer use it
func (s *PushCredentialsCollection) DeleteRow(ctx context.Context, collectionTx *siteapiutils.CollectionTx, id string, siteContext *httputils.SiteContext) error {
	credentialID, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return apiutils.ErrNotFound
	}
	_, err = siteapiutils.ControlQuery(ctx, collectionTx, (*controldb.Queries).DeletePushCredential, controldb.DeletePushCredentialParams{ID: credentialID, SiteID: &siteContext.SiteID})
	collectionTx.OnCommit(func() { push.Forget(credentialID) })
	return err
}

func (s *PushCredentialsCollection) DeleteHTMXResponse(model *sitemodels.PushCredential) templ.Component {
	return site_settings_templ.PushCredentialDeleted()
}
