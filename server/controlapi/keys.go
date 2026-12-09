package controlapi

import (
	"context"
	"log/slog"
	"net/http"
	"slices"

	"github.com/go-chi/chi/v5"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/models/controlmodels"
	"nighttroop.t1d.nz/server/components/control_templ/control_keys_templ"
	"nighttroop.t1d.nz/server/controlapi/controlcollections"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/i18n"
	"nighttroop.t1d.nz/utils/security"
)

// keyGenerations are the generations of keys the server has, KEY_SETS first, as it uses them now
func keyGenerations(ctx context.Context, controlDB *db.ControlDB) ([]controlmodels.KeyGeneration, error) {
	settings, err := controlDB.Queries.GetServerSettings(ctx)
	if err != nil {
		return nil, err
	}
	record, err := security.ParseKeySets(settings.KeySetsJson)
	if err != nil {
		return nil, err
	}
	generations, primary, replica := controlDB.ServerConfig.Security.InUse()
	models := []controlmodels.KeyGeneration{}
	for _, generation := range generations {
		models = append(models, controlmodels.KeyGeneration{Name: generation.Name, EnvVar: generation.EnvVar(), Primary: generation == primary,
			Replica: generation == replica, Disabled: slices.Contains(record.Disabled, generation.Name), EncryptionKeyPrefixes: generation.EncryptionKeyPrefixes()})
	}
	return models, nil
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
	var generations []controlmodels.KeyGeneration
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
