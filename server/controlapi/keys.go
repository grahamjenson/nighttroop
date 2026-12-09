package controlapi

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"slices"

	"github.com/go-chi/chi/v5"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/models/controlmodels"
	"nighttroop.t1d.nz/server/components/control_templ/control_keys_templ"
	"nighttroop.t1d.nz/server/controlapi/controlcollections"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/i18n"
	"nighttroop.t1d.nz/utils/s3utils"
	"nighttroop.t1d.nz/utils/security"
)

// keyGenerations are the generations of keys the server has, KEY_SETS first, as it uses them now, with how many
// stored secrets each encrypted, and how far those of no site and of the sites have moved to the primary
func keyGenerations(ctx context.Context, controlDB *db.ControlDB) (controlmodels.Keys, error) {
	keys := controlmodels.Keys{Generations: []controlmodels.KeyGeneration{}, Migration: controlDB.KeyMigration.Load(), S3: controlDB.ServerConfig.Status.S3Working}
	settings, err := controlDB.Queries.GetServerSettings(ctx)
	if err != nil {
		return keys, err
	}
	record, err := security.ParseKeySets(settings.KeySetsJson)
	if err != nil {
		return keys, err
	}
	counts, _, err := controlDB.StoredSecretsByGeneration(ctx)
	if err != nil {
		return keys, err
	}
	generations, primary, replica := controlDB.ServerConfig.Security.InUse()
	for _, generation := range generations {
		keys.Generations = append(keys.Generations, controlmodels.KeyGeneration{Name: generation.Name, EnvVar: generation.EnvVar(), Primary: generation == primary,
			Replica: generation == replica, Disabled: slices.Contains(record.Disabled, generation.Name), EncryptionKeyPrefixes: generation.EncryptionKeyPrefixes(),
			Secrets: counts[generation.Name]})
	}
	keys.UnreadableSecrets = counts[""]
	// Each row has the totals of them all, with the secrets of no site counted as a site, which is the first row
	sites, err := controlDB.Queries.GetSecretSitesByKeyPrefix(ctx, controldb.GetSecretSitesByKeyPrefixParams{Prefix: controlDB.ServerConfig.Security.PrimaryKeyPrefix(), Limit: 51})
	for _, site := range sites {
		group := controlmodels.KeySecrets{SiteID: site.SiteID, Secrets: site.Secrets, UnderPrimary: site.Under}
		keys.All = controlmodels.KeySecrets{Secrets: site.AllSecrets, UnderPrimary: site.AllUnder}
		keys.SitesTotal, keys.SitesDone = site.Sites, site.SitesDone
		if site.SiteID == "" {
			keys.Control = group
		} else if site.Under < site.Secrets {
			keys.SitesToMove = append(keys.SitesToMove, group)
		}
	}
	if keys.Control.Secrets > 0 {
		keys.SitesTotal--
	}
	if keys.Control.Secrets > 0 && keys.Control.UnderPrimary == keys.Control.Secrets {
		keys.SitesDone--
	}
	keys.Sites = controlmodels.KeySecrets{Secrets: keys.All.Secrets - keys.Control.Secrets, UnderPrimary: keys.All.UnderPrimary - keys.Control.UnderPrimary}
	return keys, err
}

// KeysHandler is each generation of keys the server has, and which is the primary. It shows no key.
func KeysHandler(w http.ResponseWriter, r *http.Request) {
	controlContext, acceptType := httputils.GetControlContext(r.Context()), httputils.GetAcceptType(r)
	generations, err := keyGenerations(r.Context(), controlContext.ControlDB)
	if err != nil {
		slog.ErrorContext(r.Context(), "Unable to read the generations of keys", "error", err)
		controlcollections.WriteError(w, r, acceptType, apiutils.ErrInternalServerError)
		return
	}
	controlcollections.WriteResponse(w, r, acceptType, http.StatusOK, generations, control_keys_templ.Keys(generations))
}

// promoteRefusals are the ids of why a generation of keys is not promoted
var promoteRefusals = map[error]string{
	db.ErrKeySetNotLoaded: "errors.control.key_set_not_loaded",
	db.ErrKeySetDisabled:  "errors.control.key_set_disabled",
	db.ErrKeySetIsPrimary: "errors.control.key_set_is_primary",
}

// PromoteKeySetHandler makes the generation of keys named in the path the primary, at once (db.PromoteKeySet). Only
// admins can, and only a generation the server has that is not disabled.
func PromoteKeySetHandler(w http.ResponseWriter, r *http.Request) {
	controlContext, acceptType := httputils.GetControlContext(r.Context()), httputils.GetAcceptType(r)
	name := chi.URLParam(r, "name")
	_, err := controlContext.ControlDB.PromoteKeySet(r.Context(), name, controlContext.IdentityModel.Name)
	if id, refused := promoteRefusals[err]; refused {
		controlcollections.WriteError(w, r, acceptType, apiutils.ErrBadBodyWithHint(i18n.NewError(id)))
		return
	}
	var generations controlmodels.Keys
	if err == nil {
		generations, err = keyGenerations(r.Context(), controlContext.ControlDB)
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "Unable to promote the generation of keys", "error", err)
		controlcollections.WriteError(w, r, acceptType, apiutils.ErrInternalServerError)
		return
	}
	controlcollections.WriteResponse(w, r, acceptType, http.StatusOK, generations, control_keys_templ.Promoted(generations, name))
}

// MigrateHandler starts a move to the primary generation of keys, as the scope says: of stored secrets
// (db.MigrateSecrets), those of no site, of the site in the path, or of each site, or of backups in S3
// (db.MigrateBackups), that of the site in the path, or of each site. It is the Keys page, which shows how far the
// move is. Only admins can, only one move runs at a time, and a site that is not there is not found.
func MigrateHandler(scope string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		controlContext, id := httputils.GetControlContext(r.Context()), chi.URLParam(r, "id")
		controlDB, by := controlContext.ControlDB, controlContext.IdentityModel.Name
		var err error
		if scope == db.MigrateSite || scope == db.MigrateBackup {
			var site *controldb.Site
			if site, err = controlDB.Queries.GetSiteInAnyState(r.Context(), controldb.GetSiteInAnyStateParams{ID: id}); err == nil && site.State == "deleted" {
				err = sql.ErrNoRows
			}
		}
		switch {
		case err != nil:
		case scope == db.MigrateBackup || scope == db.MigrateBackups:
			err = controlDB.MigrateBackups(r.Context(), by, scope, id, s3utils.NewS3Client(controlDB.ServerConfig))
		default:
			err = controlDB.MigrateSecrets(r.Context(), by, scope, id)
		}
		switch {
		case errors.Is(err, sql.ErrNoRows):
			controlcollections.WriteError(w, r, httputils.GetAcceptType(r), apiutils.ErrNotFound)
		case errors.Is(err, db.ErrKeyMigrationRunning):
			controlcollections.WriteError(w, r, httputils.GetAcceptType(r), apiutils.ErrBadBodyWithHint(i18n.NewError("errors.control.key_migration_running")))
		case errors.Is(err, db.ErrS3Off):
			controlcollections.WriteError(w, r, httputils.GetAcceptType(r), apiutils.ErrBadBodyWithHint(i18n.NewError("errors.control.key_backups_s3_off")))
		case err != nil:
			slog.ErrorContext(r.Context(), "Unable to start a move to the primary generation of keys", "error", err)
			controlcollections.WriteError(w, r, httputils.GetAcceptType(r), apiutils.ErrInternalServerError)
		default:
			KeysHandler(w, r)
		}
	}
}
