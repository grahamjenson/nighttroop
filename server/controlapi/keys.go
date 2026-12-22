package controlapi

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/models/controlmodels"
	"nighttroop.t1d.nz/server/components/control_templ/control_keys_templ"
	"nighttroop.t1d.nz/server/controlapi/controlcollections"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/i18n"
	"nighttroop.t1d.nz/utils/security"
)

// keyGenerations are the generations of keys the server has, KEY_SETS first, as it uses them now, with how many
// stored secrets each encrypted, and how far those of no site and of the sites have moved to the primary
func keyGenerations(ctx context.Context, controlDB *db.ControlDB) (controlmodels.Keys, error) {
	keys := controlmodels.Keys{Generations: []controlmodels.KeyGeneration{}, Migration: controlDB.KeyMigration.Load()}
	record, _, err := controlDB.KeySetsRecord(ctx)
	if err != nil {
		return keys, err
	}
	counts, _, err := controlDB.CountStoredSecrets(ctx, controldb.CountSecretsByKeyPrefixParams{})
	if err != nil {
		return keys, err
	}
	generations, primary, replica := controlDB.ServerConfig.Security.InUse()
	for _, generation := range generations {
		state := record.StateOf(generation.Name, primary.Name)
		keys.Generations = append(keys.Generations, controlmodels.KeyGeneration{Name: generation.Name, EnvVar: generation.EnvVar(),
			Primary: security.GenerationStates.Has(state, "encrypts"), Replica: generation == replica, Disabled: state == "disabled",
			CanPromote: security.GenerationStates.Can(state, "promote") == nil, EncryptionKeyPrefixes: generation.EncryptionKeyPrefixes(),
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
	// The 51 rows are 51 sites when the control plane has no secrets: the first 50 are given, and SitesTotal says that
	// there are more
	keys.SitesToMove = keys.SitesToMove[:min(len(keys.SitesToMove), 50)]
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

// MigrateSecretsHandler starts a move of stored secrets to the primary generation of keys (db.MigrateSecrets): those
// of no site, of the site in the path, or of each site, as the scope says. It is the Keys page, which shows how far
// the move is. Only admins can, only one move runs at a time, and a site that is not there, or is deleted, is not found.
func MigrateSecretsHandler(scope string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		controlContext, id := httputils.GetControlContext(r.Context()), chi.URLParam(r, "id")
		var err error
		if scope == db.MigrateSite {
			var site *controldb.Site
			if site, err = controlContext.ControlDB.Queries.GetSiteInAnyState(r.Context(), controldb.GetSiteInAnyStateParams{ID: id}); err == nil && site.State == "deleted" {
				err = sql.ErrNoRows
			}
		}
		if err == nil {
			err = controlContext.ControlDB.MigrateSecrets(r.Context(), controlContext.IdentityModel.Name, scope, id)
		}
		switch {
		case errors.Is(err, sql.ErrNoRows):
			controlcollections.WriteError(w, r, httputils.GetAcceptType(r), apiutils.ErrNotFound)
		case errors.Is(err, db.ErrKeyMigrationRunning):
			controlcollections.WriteError(w, r, httputils.GetAcceptType(r), apiutils.ErrBadBodyWithHint(i18n.NewError("errors.control.key_migration_running")))
		case err != nil:
			slog.ErrorContext(r.Context(), "Unable to move the stored secrets to the primary generation of keys", "error", err)
			controlcollections.WriteError(w, r, httputils.GetAcceptType(r), apiutils.ErrInternalServerError)
		default:
			KeysHandler(w, r)
		}
	}
}
