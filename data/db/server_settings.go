package db

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"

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

// KeySetsRecord is the control DB's record of which generation of keys does each job, and who last changed the server
// settings, which hold it
func (db *ControlDB) KeySetsRecord(ctx context.Context) (security.KeySets, *string, error) {
	settings, err := db.Queries.GetServerSettings(ctx)
	if err != nil {
		return security.KeySets{}, nil, err
	}
	record, err := security.ParseKeySets(settings.KeySetsJson)
	return record, settings.UpdatedByIdentityName, err
}

// recordKeySets writes the record to the control DB, as changed by the identity
func (db *ControlDB) recordKeySets(ctx context.Context, record security.KeySets, by *string) error {
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return db.Queries.UpdateKeySets(ctx, controldb.UpdateKeySetsParams{KeySetsJson: string(raw), UpdatedByIdentityName: by})
}

// LoadKeySets uses the generation of keys the server settings record as the primary, and as the replica generation,
// in place of KEY_SETS. A recorded generation that is not in the environment is an error, which stops the start.
func (db *ControlDB) LoadKeySets(ctx context.Context) error {
	record, _, err := db.KeySetsRecord(ctx)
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

// recordReplicaKeySet records the generation with name as the one the control DB's replica is made with, and uses it
func (db *ControlDB) recordReplicaKeySet(ctx context.Context, name string) error {
	db.keySetsLock.Lock()
	defer db.keySetsLock.Unlock()
	generations, _, recorded := db.ServerConfig.Security.InUse()
	if name == "" || name == recorded.Name {
		return nil
	}
	record, _, err := db.KeySetsRecord(ctx)
	if err != nil {
		return err
	}
	record.Replica = name
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	// No identity changed the settings: who last did, and when, stay
	if err := db.Queries.UpdateReplicaKeySet(ctx, controldb.UpdateReplicaKeySetParams{KeySetsJson: string(raw)}); err != nil {
		return err
	}
	return db.ServerConfig.Security.UseKeySets(generations, record)
}

// Why PromoteKeySet refuses a generation of keys
var (
	ErrKeySetNotLoaded = errors.New("the server has no generation of keys with that name")
	ErrKeySetDisabled  = errors.New("the generation of keys is disabled")
	ErrKeySetIsPrimary = errors.New("the generation of keys is the primary")
)

// PromoteKeySet makes the generation of keys with name, one the server has, the primary: new secrets, backups and
// sign ins use it at once, and each generation still reads what it made. It changes nothing else of the record, so the
// replica generation stays until the next start moves the replica to the primary (Replicate). It is undone by
// promoting the one before again.
//
// The record is written first, then the server uses it. The record is what the next start uses, so the server never
// encrypts with a primary that a restart would take back. A server that stops between the two has lost nothing: it
// made nothing with the new primary, and its next start uses it. If the keys cannot be used the same is so, and the
// error says it.
func (db *ControlDB) PromoteKeySet(ctx context.Context, name, by string) (string, error) {
	db.keySetsLock.Lock()
	defer db.keySetsLock.Unlock()
	sec := db.ServerConfig.Security
	generations, primary, _ := sec.InUse()
	record, _, err := db.KeySetsRecord(ctx)
	if err != nil {
		return "", err
	}
	if !slices.ContainsFunc(generations, func(g *security.Generation) bool { return g.Name == name }) {
		return "", ErrKeySetNotLoaded
	}
	// The generation's state allows the promote, as its state machine says, or the error says which state refused it
	if state := record.StateOf(name, primary.Name); security.GenerationStates.Can(state, "promote") != nil {
		return "", map[string]error{"disabled": ErrKeySetDisabled, "primary": ErrKeySetIsPrimary}[state]
	}
	record.Primary = name
	if err := db.recordKeySets(ctx, record, &by); err != nil {
		return "", err
	}
	if err := sec.UseKeySets(generations, record); err != nil {
		return "", fmt.Errorf("the control DB records %s as the primary generation of keys, and the server uses it only from its next start: %w", name, err)
	}
	slog.InfoContext(ctx, "Promoted a generation of keys to the primary", "from", primary.Name, "to", name, "by", by)
	db.Logs.KeySetPromotedEvent(ctx, by, primary.Name, name)
	return primary.Name, nil
}
