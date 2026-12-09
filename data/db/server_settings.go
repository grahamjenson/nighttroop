package db

import (
	"cmp"
	"context"
	"encoding/json"
	"log/slog"

	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/security"
)

// PublicSiteCreation is whether the public can create sites from the home page, which a control admin can turn off.
// It is off when the setting cannot be read, so no site is made that should not be.
func (db *ControlDB) PublicSiteCreation(ctx context.Context) bool {
	settings, err := db.Queries.GetServerSettings(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "Unable to read the server settings", "error", err)
		return false
	}
	return settings.PublicSiteCreation
}

// LoadRateLimits uses the rate limits a control admin set, kept in the server settings, in place of the env's
func (db *ControlDB) LoadRateLimits(ctx context.Context) error {
	settings, err := db.Queries.GetServerSettings(ctx)
	if err != nil {
		return err
	}
	rates := map[string]config.Rate{}
	if err := json.Unmarshal([]byte(settings.RateLimitsJson), &rates); err != nil {
		return err
	}
	db.ServerConfig.RateLimiters.SetRates(rates)
	return nil
}

// SetRateLimits uses the rate limits a control admin set, by name, in place of the env's, at once and from each start;
// one left out, not valid or the env's own uses the env's
func (db *ControlDB) SetRateLimits(ctx context.Context, rates map[string]config.Rate, by string) error {
	set, err := json.Marshal(db.ServerConfig.RateLimiters.SetRates(rates))
	if err != nil {
		return err
	}
	return db.Queries.UpdateRateLimits(ctx, controldb.UpdateRateLimitsParams{RateLimitsJson: string(set), UpdatedByIdentityName: &by})
}

// LoadKeySets uses the generation of keys the server settings record as the primary, and as the replica generation,
// in place of KEY_SETS. A recorded generation that is not in the environment is an error, which stops the start.
func (db *ControlDB) LoadKeySets(ctx context.Context) error {
	settings, err := db.Queries.GetServerSettings(ctx)
	if err != nil {
		return err
	}
	record, err := security.ParseKeySets(settings.KeySetsJson)
	if err != nil {
		return err
	}
	sec := db.ServerConfig.Security
	if len(sec.Generations()) > 1 {
		names := []string{}
		for _, generation := range sec.Generations() {
			names = append(names, generation.Name)
		}
		slog.InfoContext(ctx, "Generations of keys", "generations", names,
			"primary", cmp.Or(record.Primary, security.FirstGeneration), "replica", cmp.Or(record.Replica, security.FirstGeneration))
	}
	return sec.UseKeySets(sec.Generations(), record)
}
