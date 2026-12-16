package controlcollections

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/backup"
	"nighttroop.t1d.nz/utils/i18n"

	"github.com/a-h/templ"
	"github.com/go-chi/chi/v5"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/models/controlmodels"
	"nighttroop.t1d.nz/models/publicmodels"
	"nighttroop.t1d.nz/server/components/control_templ/control_sites_templ"
	"nighttroop.t1d.nz/utils"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/s3utils"
)

// SitesCollection lets control identities see every site, whatever its state, and admins disable and archive them
type SitesCollection struct{}

func (s *SitesCollection) GetName() string {
	return "sites"
}

// GetRoute is where the collection is in its URL, /sites
func (s *SitesCollection) GetRoute() string {
	return "sites"
}

func (s *SitesCollection) ToModel(row *controldb.Site) *controlmodels.Site {
	return controlmodels.SiteFromDB(row)
}

// SearchRows is the sites newest first, or by order last_write the longest since written to first, or by order
// db_size the largest site DB first
func (s *SitesCollection) SearchRows(ctx context.Context, query *apiutils.Query, controlContext *httputils.ControlContext) ([]*controldb.Site, error) {
	params := controlmodels.QueryToSearchSites(query)
	switch orderOf(query) {
	case "":
		return controlContext.ControlDB.Queries.SearchSites(ctx, params)
	case "last_write":
		return controlContext.ControlDB.Queries.SearchSitesByLastWrite(ctx, controldb.SearchSitesByLastWriteParams(params))
	case "db_size":
		return controlContext.ControlDB.Queries.SearchSitesByDBSize(ctx, controldb.SearchSitesByDBSizeParams(params))
	}
	return nil, &apiutils.HTTPError{Status: http.StatusBadRequest, Message: "sites can be ordered by last_write or db_size"}
}

func (s *SitesCollection) SearchHTMXResponse(models []*controlmodels.Site, query *apiutils.Query) templ.Component {
	return control_sites_templ.SitesTable(models, query.Skip, query.Limit, orderOf(query))
}

// orderOf is what a query orders by, or empty for the default
func orderOf(query *apiutils.Query) string {
	if query.Order == nil {
		return ""
	}
	return *query.Order
}

func (s *SitesCollection) GetRow(ctx context.Context, id string, controlContext *httputils.ControlContext) (*controldb.Site, error) {
	return controlContext.ControlDB.Queries.GetSiteInAnyState(ctx, controldb.GetSiteInAnyStateParams{ID: id})
}

// UpdateRow disables a live site, which stops it being served, enables a disabled one, which serves it again, or
// archives a disabled one
func (s *SitesCollection) UpdateRow(ctx context.Context, controlContext *httputils.ControlContext, oldModel *controlmodels.Site, model *controlmodels.Site) (*controldb.Site, error) {
	var err error
	switch model.State {
	case "disabled":
		err = s.disable(ctx, controlContext, oldModel)
	case "live":
		err = s.enable(ctx, controlContext, oldModel)
	case "archived":
		err = s.archive(ctx, controlContext, oldModel)
	default:
		err = apiutils.ErrBadBodyWithHint(i18n.NewError("errors.control.site_state"))
	}
	if err != nil {
		return nil, err
	}
	return s.GetRow(ctx, oldModel.ID, controlContext)
}

// disable stops serving a live site, by the site's workflow (db.MoveSite)
func (s *SitesCollection) disable(ctx context.Context, controlContext *httputils.ControlContext, oldModel *controlmodels.Site) error {
	err := controlContext.ControlDB.MoveSite(ctx, oldModel.ID, "disable", controlContext.IdentityModel.Name)
	if errors.Is(err, db.ErrSiteNotMoved) {
		return apiutils.ErrConstraintCheckFailedWithHint(i18n.NewError("errors.control.disable_live_only"))
	} else if err != nil {
		return err
	}
	controlContext.ControlDB.Logs.SiteDisabledEvent(ctx, oldModel.ID, controlContext.IdentityModel.Name)
	return nil
}

// enable serves a disabled site again; its DB is still here, so nothing else is needed
func (s *SitesCollection) enable(ctx context.Context, controlContext *httputils.ControlContext, oldModel *controlmodels.Site) error {
	err := controlContext.ControlDB.MoveSite(ctx, oldModel.ID, "enable", controlContext.IdentityModel.Name)
	if errors.Is(err, db.ErrSiteNotMoved) {
		return apiutils.ErrConstraintCheckFailedWithHint(i18n.NewError("errors.control.enable_disabled_only"))
	} else if err != nil {
		return err
	}
	controlContext.ControlDB.Logs.SiteEnabledEvent(ctx, oldModel.ID, controlContext.IdentityModel.Name)
	return nil
}

// archive uploads a disabled site's DB to its archive in S3, keeps it as its backup here, and deletes the DB. Without
// S3 it is refused, as the site admin's delete is: the archive would be on this server only.
func (s *SitesCollection) archive(ctx context.Context, controlContext *httputils.ControlContext, oldModel *controlmodels.Site) error {
	config := controlContext.ControlDB.ServerConfig
	if oldModel.State != "disabled" {
		return apiutils.ErrConstraintCheckFailedWithHint(i18n.NewError("errors.control.archive_disabled_only"))
	}
	if !config.Status.S3Working {
		return apiutils.ErrConstraintCheckFailedWithHint(i18n.NewError("errors.control.archive_needs_s3"))
	}
	started := time.Now()
	if err := controlContext.ControlDB.MoveSite(ctx, oldModel.ID, "archive", controlContext.IdentityModel.Name); err != nil {
		return err
	}
	controlContext.ControlDB.Logs.SiteArchivedEvent(ctx, oldModel.ID, controlContext.IdentityModel.Name, started)
	return nil
}

func (s *SitesCollection) UpdateHTMXResponse(model *controlmodels.Site) templ.Component {
	return control_sites_templ.SiteUpdated(model)
}

// CreateHandler creates a site at the site ID an admin picks, such as a vanity one for a special user, and shows its
// credentials once. Only admins can, and the ID must be 8 lowercase letters, like every site's, and not taken. MAX_SITES
// and turning off public site creation do not stop them.
func (s *SitesCollection) CreateHandler(w http.ResponseWriter, r *http.Request) {
	controlContext, acceptType := httputils.GetControlContext(r.Context()), httputils.GetAcceptType(r)
	model, herr := apiutils.ExtractModelFromRequest[controlmodels.Site](httputils.GetContentType(r), r)
	controlDB := controlContext.ControlDB
	if herr == nil && !utils.SyntacticallyValidateSiteID(model.ID) {
		herr = apiutils.ErrBadBodyWithHint(i18n.NewError("errors.control.site_id", i18n.Data{"Length": utils.SITE_ID_LENGTH}))
	}
	var site *db.SiteCreateResult
	if herr == nil {
		var err error
		if site, err = controlDB.CreateSiteWithID(r.Context(), model.ID); errors.Is(err, db.ErrSiteIDTaken) {
			herr = &apiutils.HTTPError{Status: http.StatusConflict, Message: err.Error()}
		} else if err != nil {
			herr = apiutils.ErrInternalServerError
		}
	}
	if herr != nil && acceptType == httputils.AcceptTypeHTMX {
		apiutils.WriteStatus(w, acceptType, herr.Status)
		control_sites_templ.SiteNotCreated(herr.Message).Render(r.Context(), w)
		return
	}
	if herr != nil {
		WriteError(w, r, acceptType, herr)
		return
	}
	info := publicmodels.NewSiteInfo{URL: site.SiteDB.URL(), AdminPassword: site.AdminPassword, AdminTotpSecret: site.TotpSecret,
		PwdNSToken: site.PwdNSToken, PwdNSURL: site.SiteDB.NSURL(), ReadOnlyNSToken: site.ReadOnlyNSToken, BackupKey: site.BackupPassword,
		RecoverURL: site.SiteDB.ServerConfig.RecoverURL()}
	WriteResponse(w, r, acceptType, http.StatusCreated, info, control_sites_templ.SiteCreated(info))
}

// SettingsHandler changes the server's settings: whether the public can create sites. Only admins can.
func (s *SitesCollection) SettingsHandler(w http.ResponseWriter, r *http.Request) {
	controlContext, acceptType := httputils.GetControlContext(r.Context()), httputils.GetAcceptType(r)
	model, herr := apiutils.ExtractModelFromRequest[controlmodels.ServerSettings](httputils.GetContentType(r), r)
	if herr != nil {
		WriteError(w, r, acceptType, herr)
		return
	}
	err := controlContext.ControlDB.Queries.UpdatePublicSiteCreation(r.Context(), controldb.UpdatePublicSiteCreationParams{
		PublicSiteCreation: model.PublicSiteCreation, UpdatedByIdentityName: &controlContext.IdentityModel.Name})
	if err != nil {
		slog.ErrorContext(r.Context(), "Unable to update the server settings", "error", err)
		WriteError(w, r, acceptType, apiutils.ErrInternalServerError)
		return
	}
	WriteResponse(w, r, acceptType, http.StatusOK, model, control_sites_templ.PublicSiteCreationChanged(model.PublicSiteCreation))
}

// DownloadDBHandler sends a control admin the site's download (backup.SiteDownload), the same zip of a snapshot of its
// DB its own admins get from Download Data, to look into what it holds. It holds the site's data, so only an admin can,
// it shares the site's few downloads a minute, and it is recorded as an event the site's own admins see. A site whose
// DB is not here, as one archived or missing, or is being restored, has none to download.
func (s *SitesCollection) DownloadDBHandler(w http.ResponseWriter, r *http.Request) {
	controlContext, acceptType := httputils.GetControlContext(r.Context()), httputils.GetAcceptType(r)
	siteID := chi.URLParam(r, "id")
	siteDB, _, err := controlContext.ControlDB.GetSite(r.Context(), siteID)
	unavailable := errors.Is(err, db.ErrSiteUnavailable)
	if err != nil && !unavailable {
		WriteError(w, r, acceptType, apiutils.ErrNotFound)
		return
	}
	if allowed, wait := httputils.WithinRateLimitAll(controlContext.ControlDB.ServerConfig.RateLimiters.SiteDownloadLimiter(siteID)); !allowed {
		WriteError(w, r, acceptType, apiutils.ErrRateLimitExceeded(wait))
		return
	}
	// The same download as the site's admin gets from its Download Data, or for an unavailable site, its DB here that
	// did not open, as it is, to fix
	var download *backup.SiteDownload
	if unavailable {
		download, err = controlContext.ControlDB.SnapshotUnavailableSite(r.Context(), siteID)
	} else {
		download, err = backup.SnapshotSite(r.Context(), siteDB.SQLiteDB, siteID)
	}
	if errors.Is(err, db.ErrNoSiteDBHere) || errors.Is(err, db.ErrSiteNotUnavailable) {
		WriteError(w, r, acceptType, apiutils.ErrNotFound)
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "failed to copy a site's DB for a control admin", "error", err)
		WriteError(w, r, acceptType, apiutils.ErrInternalServerError)
		return
	}
	defer download.Close()
	controlContext.ControlDB.Logs.SiteDBDownloadedByControlEvent(r.Context(), siteID, controlContext.IdentityModel.Name)
	if err := download.Send(w); err != nil {
		slog.ErrorContext(r.Context(), "failed to send a site's DB to a control admin", "error", err)
	}
}

// uploadTimeout is how long receiving an uploaded site DB, and answering it, can take, past the server's usual timeouts
const uploadTimeout = 10 * time.Minute

// UploadDBHandler puts the DB in the db field a control admin uploads, such as one they got with Download DB and fixed,
// in place of an unavailable site's DB, so the site is served again
func (s *SitesCollection) UploadDBHandler(w http.ResponseWriter, r *http.Request) {
	s.siteAction(w, r, control_sites_templ.SiteDBUploaded, func(controlContext *httputils.ControlContext, site *controlmodels.Site) *apiutils.HTTPError {
		reason := controlContext.ControlDB.UnavailableSites()[site.ID]
		_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(uploadTimeout))
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(uploadTimeout))
		upload, _, err := r.FormFile("db")
		if err != nil {
			return apiutils.ErrBadBodyWithHint(i18n.NewError("errors.control.upload_db_file"))
		}
		defer upload.Close()
		err = controlContext.ControlDB.UploadSiteDB(r.Context(), site.ID, upload)
		if errors.Is(err, db.ErrSiteNotUnavailable) {
			return apiutils.ErrConstraintCheckFailedWithHint(i18n.NewError("errors.control.upload_db"))
		} else if errors.Is(err, db.ErrDBDoesNotOpen) {
			return apiutils.ErrConstraintCheckFailedWithHint(i18n.NewError("errors.control.upload_db_failed"))
		} else if herr := apiutils.ErrorFor(err, s.GetName()); herr != nil {
			return herr
		}
		controlContext.ControlDB.Logs.SiteDBUploadedEvent(r.Context(), site.ID, controlContext.IdentityModel.Name, reason)
		return nil
	})
}

// RestoreVersionHandler restores an unavailable site from the version of its backup in S3 a control admin picked, such
// as an older one when the latest does not open
func (s *SitesCollection) RestoreVersionHandler(w http.ResponseWriter, r *http.Request) {
	s.siteAction(w, r, control_sites_templ.SiteVersionRestored, func(controlContext *httputils.ControlContext, site *controlmodels.Site) *apiutils.HTTPError {
		// An S3 version ID is at most 1024 characters
		versionID := r.FormValue("version_id")
		if versionID == "" || len(versionID) > 1024 {
			return apiutils.ErrConstraintCheckFailedWithHint(i18n.NewError("errors.control.restore_version"))
		}
		cfg := controlContext.ControlDB.ServerConfig
		restored, err := controlContext.ControlDB.RestoreUnavailableSite(r.Context(), site.ID, s3utils.NewS3Client(cfg).VersionDownload(versionID))
		if errors.Is(err, db.ErrSiteNotUnavailable) {
			return apiutils.ErrConstraintCheckFailedWithHint(i18n.NewError("errors.control.new_empty_db"))
		} else if err != nil || !restored {
			slog.ErrorContext(r.Context(), "Cannot restore a site from a version of its backup", "site_id", site.ID, "version_id", versionID, "error", err)
			return apiutils.ErrConstraintCheckFailedWithHint(i18n.NewError("errors.control.restore_version_failed"))
		}
		controlContext.ControlDB.Logs.SiteVersionRestoredEvent(r.Context(), site.ID, controlContext.IdentityModel.Name, versionID)
		return nil
	})
}

// NewEmptyDBHandler makes an unavailable site's DB again, empty, so the site is served again without its data, as for one
// created just before a crash, which has no backup
func (s *SitesCollection) NewEmptyDBHandler(w http.ResponseWriter, r *http.Request) {
	s.siteAction(w, r, control_sites_templ.SiteNewEmptyDB, func(controlContext *httputils.ControlContext, site *controlmodels.Site) *apiutils.HTTPError {
		// Why it was unavailable, for its event
		reason := controlContext.ControlDB.UnavailableSites()[site.ID]
		err := controlContext.ControlDB.NewEmptySiteDB(r.Context(), site.ID)
		if errors.Is(err, db.ErrSiteNotUnavailable) {
			return apiutils.ErrConstraintCheckFailedWithHint(i18n.NewError("errors.control.new_empty_db"))
		} else if herr := apiutils.ErrorFor(err, s.GetName()); herr != nil {
			return herr
		}
		controlContext.ControlDB.Logs.SiteDBMadeEmptyEvent(r.Context(), site.ID, controlContext.IdentityModel.Name, reason)
		return nil
	})
}

// PackageHandler runs the site job for a site now, packaging its days and thinning its device statuses, as each backup does before it copies the site, while its DB
// is here. Only admins can.
func (s *SitesCollection) PackageHandler(w http.ResponseWriter, r *http.Request) {
	s.siteAction(w, r, control_sites_templ.SitePackaged, func(controlContext *httputils.ControlContext, site *controlmodels.Site) *apiutils.HTTPError {
		if site.State != "live" && site.State != "disabled" {
			return apiutils.ErrConstraintCheckFailedWithHint(i18n.NewError("errors.control.package"))
		}
		started := time.Now()
		sizeKB, err := controlContext.ControlDB.PackageSite(r.Context(), site.ID)
		if herr := apiutils.ErrorFor(err, s.GetName()); herr != nil {
			return herr
		}
		controlContext.ControlDB.Logs.SitePackagedEvent(r.Context(), site.ID, controlContext.IdentityModel.Name, started, site.EstimatedDbSizeKb, sizeKB)
		return nil
	})
}

// siteAction does an admin's action to the site in the URL, then answers with the site as the action left it, shown in
// its component. When there is no such site, it is not found and the action is not done.
func (s *SitesCollection) siteAction(w http.ResponseWriter, r *http.Request, component func(*controlmodels.Site) templ.Component,
	action func(*httputils.ControlContext, *controlmodels.Site) *apiutils.HTTPError) {
	controlContext, acceptType := httputils.GetControlContext(r.Context()), httputils.GetAcceptType(r)
	site, herr := get(r.Context(), s, chi.URLParam(r, "id"), controlContext)
	if herr == nil && site == nil {
		herr = apiutils.ErrNotFound
	}
	if herr == nil {
		herr = action(controlContext, site)
	}
	if herr == nil {
		site, herr = get(r.Context(), s, site.ID, controlContext)
	}
	if herr != nil {
		WriteError(w, r, acceptType, herr)
		return
	}
	WriteResponse(w, r, acceptType, http.StatusOK, site, component(site))
}
