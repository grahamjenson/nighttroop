package sitecollections

import (
	"context"
	"log/slog"
	"net/http"
	"strings"

	"github.com/a-h/templ"
	"github.com/go-chi/chi/v5"
	"nighttroop.t1d.nz/data/events"
	"nighttroop.t1d.nz/server/components/site_templ"
	"nighttroop.t1d.nz/server/siteapi/siteapiutils"

	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/can"
	"nighttroop.t1d.nz/utils/httputils"
)

type CollectionBase[R, M any] interface {
	// GetName is what the collection is called, which its permissions and errors use
	GetName() string
	// GetRoute is where the collection is in its URL, e.g. sync for /settings/connectors
	GetRoute() string
	ToModel(row *R, siteContext *httputils.SiteContext) *M
	GetRow(ctx context.Context, collectionTx *siteapiutils.CollectionTx, id string, siteContext *httputils.SiteContext) (*R, error)
}

type CollectionCreate[R, M any] interface {
	CollectionBase[R, M]

	CreateRow(ctx context.Context, collectionTx *siteapiutils.CollectionTx, id *string, siteContext *httputils.SiteContext, model *M) (*R, error)
	CreateHTMXResponse(model *M) templ.Component
}

// CollectionNew is a collection added to in a modal of all its fields
type CollectionNew[R, M any] interface {
	CollectionCreate[R, M]
	NewHTMXResponse() templ.Component
}

// CollectionNewFrom is a collection added to in a modal that reads the site's data first, such as presets to start
// its fields at, which the request can pick
type CollectionNewFrom[R, M any] interface {
	CollectionCreate[R, M]
	NewFromHTMXResponse(ctx context.Context, collectionTx *siteapiutils.CollectionTx, r *http.Request, siteContext *httputils.SiteContext) (templ.Component, error)
}

type CollectionUpdate[R, M any] interface {
	CollectionBase[R, M]

	UpdateRow(ctx context.Context, collectionTx *siteapiutils.CollectionTx, siteContext *httputils.SiteContext, oldModel *M, model *M) (*R, error)
	UpdateHTMXResponse(model *M) templ.Component
}

// CollectionUpsert is a collection whose update creates what is not there yet, as each type of connector has one
type CollectionUpsert[R, M any] interface {
	CollectionCreate[R, M]
	CollectionUpdate[R, M]
	Upserts()
}

type CollectionGet[R, M any] interface {
	CollectionBase[R, M]
	GetHTMXResponse(model *M) templ.Component
}

type CollectionSearch[R, M any] interface {
	CollectionBase[R, M]

	SearchRows(ctx context.Context, collectionTx *siteapiutils.CollectionTx, query *apiutils.Query, siteContext *httputils.SiteContext) ([]*R, error)
	SearchHTMXResponse(models []*M, query *apiutils.Query) templ.Component
}

// CollectionTotals is a searched collection that counts every row its search matches, over all its pages
type CollectionTotals interface {
	SearchTotals(ctx context.Context, collectionTx *siteapiutils.CollectionTx, query *apiutils.Query, siteContext *httputils.SiteContext) (*apiutils.Totals, error)
}

// CollectionFill is a collection whose models read more of the site's data than their rows, such as a temp basal's
// scheduled basal, once for all the models of a request
type CollectionFill[M any] interface {
	FillModels(ctx context.Context, collectionTx *siteapiutils.CollectionTx, models []*M, siteContext *httputils.SiteContext) error
}

type CollectionDelete[R, M any] interface {
	CollectionBase[R, M]

	DeleteRow(ctx context.Context, collectionTx *siteapiutils.CollectionTx, id string, siteContext *httputils.SiteContext) error
	DeleteHTMXResponse(model *M) templ.Component
}

// //
// HANDLERS
// //
func CreateHandler[R, M any](collection CollectionCreate[R, M]) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {

		siteContext := SiteContextFor(w, r, collection.GetName(), can.ActionCreate)
		if siteContext == nil {
			return
		}

		requestModel, herr := apiutils.ExtractModelFromRequest[M](siteContext.ContentType, r)
		if herr != nil {
			writeError(w, r, siteContext.AcceptType, herr)
			return
		}

		tx := siteapiutils.NewCollectionTx(r.Context(), siteContext)
		defer tx.Rollback()
		herr = create(r.Context(), tx, collection, nil, siteContext, requestModel)
		if herr = tx.Finish(herr); herr != nil {
			writeError(w, r, siteContext.AcceptType, herr)
			return
		}

		r = withTotals(r, collection, siteContext)
		WriteResponse(w, r, siteContext, http.StatusCreated, requestModel, collection.CreateHTMXResponse(requestModel), false)
	}
}

// NewHandler is the modal to add a record in, for whoever can add one
func NewHandler[R, M any](collection CollectionNew[R, M]) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		siteContext := SiteContextFor(w, r, collection.GetName(), can.ActionCreate)
		if siteContext == nil {
			return
		}
		WriteResponse(w, r, siteContext, http.StatusOK, nil, collection.NewHTMXResponse(), true)
	}
}

// NewFromHandler is the modal to add a record in, read from the site's data, for whoever can add one
func NewFromHandler[R, M any](collection CollectionNewFrom[R, M]) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		siteContext := SiteContextFor(w, r, collection.GetName(), can.ActionCreate)
		if siteContext == nil {
			return
		}
		tx := siteapiutils.NewReadCollectionTx(r.Context(), siteContext)
		defer tx.Rollback()
		component, err := collection.NewFromHTMXResponse(r.Context(), tx, r, siteContext)
		if herr := tx.Finish(apiutils.ErrorFor(err, collection.GetName())); herr != nil {
			writeError(w, r, siteContext.AcceptType, herr)
			return
		}
		WriteResponse(w, r, siteContext, http.StatusOK, nil, component, true)
	}
}

///////
// UPDATE
///////

// UpdateHandler updates the model with the URL's id
func UpdateHandler[R, M any](collection CollectionUpdate[R, M]) http.HandlerFunc {
	return updateHandler(collection, nil, can.ActionUpdate)
}

// UpsertHandler creates the model with the URL's id, or updates it when there is one
func UpsertHandler[R, M any](collection CollectionUpsert[R, M]) http.HandlerFunc {
	return updateHandler(collection, collection, can.ActionCreate, can.ActionUpdate)
}

// updateHandler updates the model with the URL's id; when there is none, creator creates it, or without one it is not found
func updateHandler[R, M any](collection CollectionUpdate[R, M], creator CollectionCreate[R, M], actions ...can.Action) http.HandlerFunc {

	return func(w http.ResponseWriter, r *http.Request) {

		siteContext := SiteContextFor(w, r, collection.GetName(), actions...)
		if siteContext == nil {
			return
		}
		id := chi.URLParam(r, "id")

		requestModel, herr := apiutils.ExtractModelFromRequest[M](siteContext.ContentType, r)
		if herr != nil {
			writeError(w, r, siteContext.AcceptType, herr)
			return
		}

		tx := siteapiutils.NewCollectionTx(r.Context(), siteContext)
		defer tx.Rollback()
		oldModel, oldRow, herr := get(r.Context(), tx, collection, id, siteContext)
		switch {
		case herr != nil:
		case oldModel != nil:
			herr = update(r.Context(), tx, collection, siteContext, oldModel, oldRow, requestModel)
		case creator != nil:
			herr = create(r.Context(), tx, creator, &id, siteContext, requestModel)
		default:
			herr = apiutils.ErrNotFound
		}
		if herr = tx.Finish(herr); herr != nil {
			writeError(w, r, siteContext.AcceptType, herr)
			return
		}

		r = withTotals(r, collection, siteContext)
		WriteResponse(w, r, siteContext, http.StatusOK, requestModel, collection.UpdateHTMXResponse(requestModel), false)
	}
}

/////
// READ
/////

func SearchHandler[R, M any](collection CollectionSearch[R, M]) http.HandlerFunc {

	return func(w http.ResponseWriter, r *http.Request) {

		siteContext := SiteContextFor(w, r, collection.GetName(), can.ActionSearch)
		if siteContext == nil {
			return
		}

		query, herr := apiutils.QueryFromParams(r.URL.Query())
		if herr != nil {
			writeError(w, r, siteContext.AcceptType, herr)
			return
		}
		if query.BeforeDate != nil {
			query.BeforeDay(siteContext.GetSettings().Location())
		}
		tx := siteapiutils.NewReadCollectionTx(r.Context(), siteContext)
		defer tx.Rollback()
		models, herr := search(r.Context(), tx, collection, query, siteContext)
		var totals *apiutils.Totals
		if counted, ok := collection.(CollectionTotals); ok && herr == nil {
			var err error
			totals, err = counted.SearchTotals(r.Context(), tx, query, siteContext)
			herr = apiutils.ErrorFor(err, collection.GetName())
		}
		if herr = tx.Finish(herr); herr != nil {
			writeError(w, r, siteContext.AcceptType, herr)
			return
		}

		r = r.WithContext(apiutils.WithTotals(r.Context(), totals))
		result := &apiutils.SearchResult[M]{Items: models, Skip: query.Skip, Limit: query.Limit, Totals: totals}
		WriteResponse(w, r, siteContext, http.StatusOK, result, collection.SearchHTMXResponse(models, query), true)
	}
}

func GetHandler[R, M any](collection CollectionGet[R, M]) http.HandlerFunc {

	return func(w http.ResponseWriter, r *http.Request) {

		siteContext := SiteContextFor(w, r, collection.GetName(), can.ActionGet)
		if siteContext == nil {
			return
		}

		id := chi.URLParam(r, "id")
		tx := siteapiutils.NewReadCollectionTx(r.Context(), siteContext)
		defer tx.Rollback()
		model, _, herr := get(r.Context(), tx, collection, id, siteContext)
		if herr == nil && model == nil {
			herr = apiutils.ErrNotFound
		}
		if herr = tx.Finish(herr); herr != nil {
			writeError(w, r, siteContext.AcceptType, herr)
			return
		}

		WriteResponse(w, r, siteContext, http.StatusOK, model, collection.GetHTMXResponse(model), true)
	}
}

// ////
// DELETE
// ////

func DeleteHandler[R, M any](collection CollectionDelete[R, M]) http.HandlerFunc {

	return func(w http.ResponseWriter, r *http.Request) {

		siteContext := SiteContextFor(w, r, collection.GetName(), can.ActionDelete)
		if siteContext == nil {
			return
		}

		id := chi.URLParam(r, "id")
		if id == "" {
			writeError(w, r, siteContext.AcceptType, apiutils.ErrBadRequest)
			return
		}

		tx := siteapiutils.NewCollectionTx(r.Context(), siteContext)
		defer tx.Rollback()
		model, row, herr := get(r.Context(), tx, collection, id, siteContext)
		if herr == nil && model == nil {
			herr = apiutils.ErrNotFound
		}
		if herr != nil {
			writeError(w, r, siteContext.AcceptType, herr)
			return
		}

		herr = tx.Finish(delete(r.Context(), siteContext, tx, collection, id, row))
		if herr != nil {
			writeError(w, r, siteContext.AcceptType, herr)
			return
		}

		if siteContext.AcceptType == httputils.AcceptTypeHTML {
			// return to the page they came from
			http.Redirect(w, r, r.Referer(), http.StatusSeeOther)
			return
		}

		status := http.StatusOK
		apiutils.WriteStatus(w, siteContext.AcceptType, status)

		switch siteContext.AcceptType {
		case httputils.AcceptTypeHTMX:
			collection.DeleteHTMXResponse(model).Render(withTotals(r, collection, siteContext).Context(), w)
		default:
			w.Write([]byte(`{"status":"deleted"}`))
		}
	}
}

// ////
// UTILS
// ////

// SiteContextFor is the request's site context when its identity can do every action on the store; otherwise it writes the error and is nil
func SiteContextFor(w http.ResponseWriter, r *http.Request, collectionName string, actions ...can.Action) *httputils.SiteContext {
	siteContext := httputils.GetSiteContext(r.Context())
	if siteContext == nil {
		slog.ErrorContext(r.Context(), "site context is nil")
		writeError(w, r, httputils.GetAcceptType(r), apiutils.ErrNotFound)
		return nil
	}
	for _, action := range actions {
		if !can.IdentityAccessStore(siteContext.IdentityModel, collectionName, can.Action(action)) {
			writeError(w, r, siteContext.AcceptType, apiutils.ErrForbidden)
			return nil
		}
	}
	return siteContext
}

// withTotals is the request with the totals of a collection that counts them as they are now, after a record of it
// was added, edited or deleted, when HTMX is answered: the answer puts them in the totals box of the record's data page
func withTotals(r *http.Request, collection any, siteContext *httputils.SiteContext) *http.Request {
	counted, ok := collection.(CollectionTotals)
	if !ok || siteContext.AcceptType != httputils.AcceptTypeHTMX {
		return r
	}
	tx := siteapiutils.NewReadCollectionTx(r.Context(), siteContext)
	defer tx.Rollback()
	totals, err := counted.SearchTotals(r.Context(), tx, &apiutils.Query{}, siteContext)
	if err != nil {
		slog.WarnContext(r.Context(), "cannot count the records for the totals box", "error", err)
		return r
	}
	return r.WithContext(apiutils.WithTotals(r.Context(), totals))
}

// WriteResponse sends HTMX the component, a browser the component (in the site's page when fullPage), and anything else
// the model as JSON. A page, loaded in full or opened in the main content, is in its hub's tabs.
func WriteResponse(w http.ResponseWriter, r *http.Request, siteContext *httputils.SiteContext, status int, model any, component templ.Component, fullPage bool) {
	apiutils.WriteStatus(w, siteContext.AcceptType, status)
	switch siteContext.AcceptType {
	case httputils.AcceptTypeHTMX:
		if fullPage && replacesPage(r) {
			component = site_templ.InHub(r.URL.Path, component, true)
		}
		component.Render(r.Context(), w)
	case httputils.AcceptTypeHTML:
		if fullPage {
			component = site_templ.FullPage(r.URL.Path, component)
		}
		component.Render(r.Context(), w)
	default:
		apiutils.WriteModelJSON(w, status, model)
	}
}

// replacesPage is whether an HTMX request swaps the whole page in the main content, as the header's links, the hubs'
// tabs and the pagers do, rather than a part of it, such as a table, a form's answer, a modal or a live update
func replacesPage(r *http.Request) bool {
	target := r.Header.Get("HX-Target")
	return target == "main-content" || strings.HasSuffix(target, "#main-content")
}

// writeError sends HTMX the error as a toast, which forms add to #toaster, and anything else the error as it writes itself.
// A toast shows only what was written for users: a server error, or one in the server's own words, says it is on the
// Errors page, which keeps its words.
func writeError(w http.ResponseWriter, r *http.Request, acceptType httputils.AcceptType, herr *apiutils.HTTPError) {
	if acceptType != httputils.AcceptTypeHTMX {
		herr.Write(acceptType, w)
		return
	}
	httputils.SetErrorReason(r.Context(), herr.Message)
	apiutils.WriteStatus(w, acceptType, herr.Status)
	if herr.Status >= http.StatusInternalServerError || herr.Internal {
		siteContext := httputils.GetSiteContext(r.Context())
		admin := siteContext != nil && siteContext.IdentityModel != nil && can.IdentityAdministerSite(siteContext.IdentityModel.Role)
		site_templ.SiteErrorRecorded(admin).Render(r.Context(), w)
		return
	}
	site_templ.SiteError(herr.UserMessage(r.Context())).Render(r.Context(), w)
}

// get is the model and its row, or nil when there is none
func get[R, M any](ctx context.Context, tx *siteapiutils.CollectionTx, collection CollectionBase[R, M], id string, siteContext *httputils.SiteContext) (*M, *R, *apiutils.HTTPError) {
	row, err := collection.GetRow(ctx, tx, id, siteContext)
	model, herr := apiutils.Found(row, err, collection.GetName(), apiutils.WithContext(collection.ToModel, siteContext))
	if model == nil {
		return nil, nil, herr
	}
	if herr := fill(ctx, tx, collection, siteContext, model); herr != nil {
		return nil, nil, herr
	}
	return model, row, nil
}

func search[R, M any](ctx context.Context, tx *siteapiutils.CollectionTx, collection CollectionSearch[R, M], query *apiutils.Query, siteContext *httputils.SiteContext) ([]*M, *apiutils.HTTPError) {
	rows, err := collection.SearchRows(ctx, tx, query, siteContext)
	models, herr := apiutils.Searched(rows, err, collection.GetName(), apiutils.WithContext(collection.ToModel, siteContext))
	if herr != nil {
		return nil, herr
	}
	return models, fill(ctx, tx, collection, siteContext, models...)
}

// fill reads what the models need beyond their rows when the collection is a CollectionFill
func fill[R, M any](ctx context.Context, tx *siteapiutils.CollectionTx, collection CollectionBase[R, M], siteContext *httputils.SiteContext, models ...*M) *apiutils.HTTPError {
	filler, ok := collection.(CollectionFill[M])
	if !ok || len(models) == 0 {
		return nil
	}
	return apiutils.ErrorFor(filler.FillModels(ctx, tx, models, siteContext), collection.GetName())
}

func create[R, M any](ctx context.Context, tx *siteapiutils.CollectionTx, collection CollectionCreate[R, M], id *string, siteContext *httputils.SiteContext, model *M) *apiutils.HTTPError {
	if herr := checkLimits(collection.GetName(), model, siteContext, false); herr != nil {
		return herr
	}
	row, err := collection.CreateRow(ctx, tx, id, siteContext, model)
	if herr := apiutils.ErrorFor(err, collection.GetName()); herr != nil {
		return herr
	}
	reportChange(tx, events.Created, row)
	*model = *collection.ToModel(row, siteContext)
	return fill(ctx, tx, collection, siteContext, model)
}

func update[R, M any](ctx context.Context, tx *siteapiutils.CollectionTx, collection CollectionUpdate[R, M], siteContext *httputils.SiteContext, oldModel *M, oldRow *R, model *M) *apiutils.HTTPError {
	if herr := checkLimits(collection.GetName(), model, siteContext, true); herr != nil {
		return herr
	}
	row, err := collection.UpdateRow(ctx, tx, siteContext, oldModel, model)
	if herr := apiutils.ErrorFor(err, collection.GetName()); herr != nil {
		return herr
	}
	tx.ReportChange(events.Updated, row, oldRow)
	*model = *collection.ToModel(row, siteContext)
	return fill(ctx, tx, collection, siteContext, model)
}

// delete deletes the row read as the model, so the change can say what was deleted
func delete[R, M any](ctx context.Context, siteContext *httputils.SiteContext, tx *siteapiutils.CollectionTx, collection CollectionDelete[R, M], id string, row *R) *apiutils.HTTPError {

	if herr := apiutils.ErrorFor(collection.DeleteRow(ctx, tx, id, siteContext), collection.GetName()); herr != nil {
		return herr
	}
	reportChange(tx, events.Deleted, row)
	return nil
}

// reportChange reports a change to the site's own rows, to be published once the transaction commits, only to the site
func reportChange[R any](tx *siteapiutils.CollectionTx, action events.Action, row *R) {
	tx.ReportChange(action, row, nil)
}
